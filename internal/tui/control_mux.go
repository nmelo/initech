// control_mux.go multiplexes a single yamux control stream so multiple
// RemotePanes can send concurrent requests without interleaving responses.
// A single reader goroutine routes responses by ID to waiting callers, and
// routes unsolicited events to a broadcast channel.
package tui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// RequestHandler is called when the remote end sends a command (a message with
// both an ID and an Action). The handler processes the command and returns a
// response. Used by the TUI to handle forward_send from the daemon.
type RequestHandler func(resp ControlResp) ControlResp

// ControlMux multiplexes a yamux control stream for concurrent request/response
// use by multiple RemotePanes. Each Request call gets a unique ID, writes the
// command, and waits for the response with that ID. A single readLoop goroutine
// reads all messages and dispatches by ID.
type ControlMux struct {
	scanner *bufio.Scanner // the handshake's, to read on from (newControlMuxFrom); nil: a fresh one
	conn    net.Conn
	writeMu sync.Mutex // Serializes writes to the control stream.
	nextID  atomic.Uint64

	pendingMu sync.Mutex
	pending   map[string]chan ControlResp // Request ID -> response channel.

	events    chan ControlResp  // Unsolicited server-pushed messages (no ID).
	done      chan struct{}     // Closed when readLoop exits.
	onRequest RequestHandler    // Handler for incoming commands (ID + Action). May be nil.
	requests  *targetSerializer // Runs incoming commands off readLoop, in order per target.

	// stream_added announcements never share events' drop-oldest buffer: a
	// lost one leaves an agent's stream unbound in this window (ini-c5jv).
	// They queue here instead, unbounded (one entry per agent window 1 adds),
	// and annReady signals that the queue is non-empty.
	annMu    sync.Mutex
	anns     []ControlResp
	annReady chan struct{}
}

// NewControlMux creates a multiplexer for the given control stream connection
// and starts the background reader goroutine.
func NewControlMux(conn net.Conn) *ControlMux {
	return newControlMuxFrom(conn, nil)
}

// newControlMuxFrom is NewControlMux reading on with the scanner that read
// the handshake (ini-vlq4). A scanner reads ahead: frames window 1 wrote
// right behind stream_map (replay_done, the strips, the agent order) can
// already sit in the handshake scanner's buffer, and a second scanner on the
// same stream never sees them. nil makes a fresh scanner, as before.
func newControlMuxFrom(conn net.Conn, sc *bufio.Scanner) *ControlMux {
	m := &ControlMux{
		scanner:  sc,
		conn:     conn,
		pending:  make(map[string]chan ControlResp),
		events:   make(chan ControlResp, 32),
		annReady: make(chan struct{}, 1),
		done:     make(chan struct{}),
		requests: newTargetSerializer(),
	}
	go m.readLoop()
	return m
}

// Request sends a command on the control stream and waits for the correlated
// response (matched by ID). Returns an error if the stream is closed or the
// request times out after 10 seconds.
func (m *ControlMux) Request(cmd ControlCmd) (ControlResp, error) {
	id := fmt.Sprintf("r%d", m.nextID.Add(1))
	cmd.ID = id

	ch := make(chan ControlResp, 1)
	m.pendingMu.Lock()
	m.pending[id] = ch
	m.pendingMu.Unlock()

	defer func() {
		m.pendingMu.Lock()
		delete(m.pending, id)
		m.pendingMu.Unlock()
	}()

	// Write the command.
	data, _ := json.Marshal(cmd)
	m.writeMu.Lock()
	m.conn.SetWriteDeadline(time.Now().Add(networkWriteTimeout))
	_, err := m.conn.Write(data)
	if err == nil {
		_, err = m.conn.Write([]byte("\n"))
	}
	m.writeMu.Unlock()
	if err != nil {
		return ControlResp{}, fmt.Errorf("write: %w", err)
	}

	// Wait for the response.
	select {
	case resp := <-ch:
		return resp, nil
	case <-m.done:
		return ControlResp{}, fmt.Errorf("control stream closed")
	case <-time.After(requestWait(cmd.Action)):
		return ControlResp{}, fmt.Errorf("request timeout")
	}
}

// requestWait is how long a request waits for its reply. A send is answered
// only after delivery, which may first wait out the typing hold.
func requestWait(action string) time.Duration {
	if action == "send" || action == "send_after" || action == "forward_send" || action == "forward_send_after" {
		return sendReplyWait()
	}
	return 10 * time.Second
}

// RequestRaw sends an arbitrary JSON-encodable payload on the control stream
// and waits for the correlated response. The payload must serialise to a JSON
// object with a top-level "id" field; if the field is empty, RequestRaw
// generates a fresh ID and overwrites it via a marshal-then-merge pass.
//
// Used for control commands whose payload struct is not ControlCmd (for
// example, ConfigureAgentCmd and StopAgentCmd).
func (m *ControlMux) RequestRaw(payload any) (ControlResp, error) {
	id := fmt.Sprintf("r%d", m.nextID.Add(1))

	// Marshal once to a generic map so we can inject/override the ID without
	// reflecting on the caller's struct. This keeps the mux agnostic to the
	// concrete payload type.
	raw, err := json.Marshal(payload)
	if err != nil {
		return ControlResp{}, fmt.Errorf("marshal payload: %w", err)
	}
	var asMap map[string]any
	if err := json.Unmarshal(raw, &asMap); err != nil {
		return ControlResp{}, fmt.Errorf("payload must be a JSON object: %w", err)
	}
	asMap["id"] = id
	data, err := json.Marshal(asMap)
	if err != nil {
		return ControlResp{}, fmt.Errorf("re-marshal with id: %w", err)
	}

	ch := make(chan ControlResp, 1)
	m.pendingMu.Lock()
	m.pending[id] = ch
	m.pendingMu.Unlock()
	defer func() {
		m.pendingMu.Lock()
		delete(m.pending, id)
		m.pendingMu.Unlock()
	}()

	m.writeMu.Lock()
	m.conn.SetWriteDeadline(time.Now().Add(networkWriteTimeout))
	_, werr := m.conn.Write(data)
	if werr == nil {
		_, werr = m.conn.Write([]byte("\n"))
	}
	m.writeMu.Unlock()
	if werr != nil {
		return ControlResp{}, fmt.Errorf("write: %w", werr)
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-m.done:
		return ControlResp{}, fmt.Errorf("control stream closed")
	case <-time.After(10 * time.Second):
		return ControlResp{}, fmt.Errorf("request timeout")
	}
}

// Events returns a channel that receives unsolicited server-pushed messages
// (responses with no ID, such as forward_send or stream_added events).
func (m *ControlMux) Events() <-chan ControlResp {
	return m.events
}

// Done returns a channel that is closed when the read loop exits (stream died).
func (m *ControlMux) Done() <-chan struct{} {
	return m.done
}

// SetRequestHandler registers a callback for incoming commands (messages with
// both an ID and an Action field). The handler processes the command and
// returns a response that is written back with the same ID.
func (m *ControlMux) SetRequestHandler(h RequestHandler) {
	m.onRequest = h
}

// Close shuts down the multiplexer by closing the underlying connection.
func (m *ControlMux) Close() {
	m.conn.Close()
}

// streamAddedAction announces a stream window 1 opened for an agent it added.
const streamAddedAction = "stream_added"

// Announcements is signalled when stream_added announcements are waiting;
// TakeAnnouncements returns them.
func (m *ControlMux) Announcements() <-chan struct{} { return m.annReady }

// TakeAnnouncements returns every queued stream_added in arrival order and
// empties the queue.
func (m *ControlMux) TakeAnnouncements() []ControlResp {
	m.annMu.Lock()
	defer m.annMu.Unlock()
	out := m.anns
	m.anns = nil
	return out
}

func (m *ControlMux) queueAnnouncement(resp ControlResp) {
	m.annMu.Lock()
	m.anns = append(m.anns, resp)
	m.annMu.Unlock()
	select {
	case m.annReady <- struct{}{}:
	default: // already signalled; the consumer takes the whole queue
	}
}

// readLoop reads JSON lines from the control stream and routes them to
// waiting callers (by ID) or to the events channel (no ID).
func (m *ControlMux) readLoop() {
	defer close(m.done)
	scanner := m.scanner
	if scanner == nil {
		scanner = NewIPCScanner(m.conn)
	}
	for scanner.Scan() {
		var resp ControlResp
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			continue // Malformed line, skip.
		}

		if resp.ID != "" {
			// Check for a waiting caller first (outgoing request response).
			// Delete the entry atomically with the lookup (ini-5my1): a
			// duplicate response for the same ID -- e.g. a peer that resends
			// after Request already abandoned the entry via a write-timeout
			// error path -- then finds no registration at all, rather than a
			// stale channel nobody is draining.
			m.pendingMu.Lock()
			ch, ok := m.pending[resp.ID]
			if ok {
				delete(m.pending, resp.ID)
			}
			m.pendingMu.Unlock()
			if ok {
				// Non-blocking send (ini-5my1): ch has capacity 1 and, by
				// construction above, this is the only send this readLoop
				// will ever attempt against this specific channel, so the
				// default case should be unreachable in practice. It exists
				// as defense in depth against a caller abandoning ch (e.g. a
				// Request that gave up after its own 10s timeout) so a
				// blocked send can never wedge this, the sole reader of the
				// shared control stream for every RemotePane on this peer.
				select {
				case ch <- resp:
				default:
					LogDebug("control_mux", "dropped response: no receiver",
						"id", resp.ID)
				}
			} else if resp.Action != "" && m.onRequest != nil {
				// Incoming command from the remote end (ID + Action, no
				// pending caller). Dispatch to the request handler and
				// write the response back with the same ID.
				// Off this loop: a forwarded send may wait out the typing
				// hold, and this is the sole reader for every reply on the
				// connection. Same-target commands keep their order.
				req := resp
				m.requests.Run(req.Target, func() {
					reply := m.onRequest(req)
					reply.ID = req.ID
					data, _ := json.Marshal(reply)
					m.writeMu.Lock()
					m.conn.Write(data)         //nolint:errcheck
					m.conn.Write([]byte("\n")) //nolint:errcheck
					m.writeMu.Unlock()
				})
			}
		} else if resp.Action == streamAddedAction || resp.Action == stripAction || resp.Action == agentOrderAction {
			// A strip rides the same lossless, ordered queue: a dropped one
			// would leave a window drawing an old list (D8).
			m.queueAnnouncement(resp)
		} else {
			// Unsolicited event: send to the events channel (non-blocking).
			select {
			case m.events <- resp:
			default:
				// Events channel full; drop oldest.
				// Safe: single writer goroutine guarantees no concurrent
				// push between drain and insert.
				select {
				case <-m.events:
				default:
				}
				m.events <- resp
			}
		}
	}
}
