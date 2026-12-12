package tui

import (
	"bytes"
	"errors"
	"sync"
	"time"

	"github.com/charmbracelet/x/xpty"
)

// A CHILD THAT STOPS READING WEDGES ITS OWN PANE AND NOTHING ELSE (ini-7rd).
//
// A write to a PTY master blocks once the child's input is full, and a child
// that stops reading never empties it. That single blocking write sat under
// everything that talks to a child: every operator key, paste and mouse event
// on the main goroutine, every send (holding sendMu, which the main goroutine's
// suspend then waited on), and the emulator's own replies to terminal queries,
// which readLoop writes from inside emu.Write holding renderMu. Any one of them
// froze the whole rig: north's main loop sat 7 minutes on one such write.
//
// So exactly one place writes to a child: the drain below, which owns
// ptmx.Write. Everything else queues, and queueing never blocks. responseLoop
// keeps reading the emulator's pipe and hands the bytes here, so emu.SendKey
// and the emulator's replies cannot block either: a full queue drops, it never
// stops the reader. A blocked write cannot be cancelled, only abandoned, so its
// bytes may still land if the child resumes; that is why the send path below
// never resends a body any of which reached the drain.

const (
	// inputQueueCap is how many writes a pane may have waiting. A key is one
	// item and a paste is one item of any size. Past it the pane is wedged and
	// its input is dropped: a pane that is not reading cannot take keys anyway.
	inputQueueCap = 256
	// sendWriteBound is how long a send waits for one of its own writes.
	sendWriteBound = 2 * time.Second
	// inputChunkSize splits a large write, so one huge paste does not hold a
	// single write(2) for its whole length.
	inputChunkSize = 64 * 1024
	// Claude interprets ESC plus the next byte as Alt. At 120 ms a
	// separately pressed Esc followed by b leaves the b in the draft.
	replayEscapeGap = 120 * time.Millisecond
	// After a send Codex 0.177.3 can treat even "yes" as a paste and
	// the following Enter as a newline. At 350 ms it submitted both
	// three and nineteen characters. At 200 ms it still added a line.
	replayCodexEnterGap = 350 * time.Millisecond
)

// stoppedReadingVerdictReason is the sender's verdict for a body partly handed
// to a write that never returned. It states the duplicate risk, because that
// risk is why the message is not sent again.
const stoppedReadingVerdictReason = "the pane stopped reading its input while this message was being written; " +
	"it will not be sent again, because a resend could duplicate it if the agent resumes"

var errInputClosed = errors.New("pane input closed")

// childWrite is what became of a write a send waited for.
type childWrite int

const (
	childWritten    childWrite = iota // Every byte reached the child's terminal.
	childNotReached                   // None of it reached the drain: safe to hold and redeliver.
	childPartial                      // It reached the drain and did not finish: never resend.
)

// A replay can need a pause after Esc or before Enter, even at offset
// zero when the text has already moved to a different write.
type replayPause struct {
	offset int
	delay  time.Duration // Zero waits only the remainder from a previous write.
}

// inputItem is one write to the child.
type inputItem struct {
	current    func() bool    // An agent key expires if its screen or operator input changed in the queue.
	withheld   *pendingSubmit // A manual Enter must claim this send just before writing.
	data       []byte
	paste      bool // One complete operator paste, including any literal CRs.
	pauses     []replayPause
	replayed   bool          // Internal key boundaries were recorded before merging.
	replayText bool          // This write ends in replayed Codex text.
	done       chan struct{} // Closed when the write ended; nil when nobody waits.
	n          int           // Bytes written. Read after done is closed.
	err        error         // Read after done is closed.
}

// paneInput is the pane's input queue. The zero value is ready: the drain
// exists only while there is something to write, so a pane has no goroutine to
// start or stop for it.
type paneInput struct {
	mu         sync.Mutex
	q          []*inputItem
	current    *inputItem // The write in progress.
	draining   bool
	closed     bool
	wedged     bool       // Set by a full queue or a send's bound; cleared when the stuck write returns.
	dropped    int        // Items dropped this wedge. Keys and emulator replies share the pipe, so one count.
	replayTail *inputItem // Last queued item in the current replay, nil outside replay.
	enterAfter time.Time  // Only the drain reads or writes this, across queue items and drains.
}

// A hold releases a burst of already accepted input. Let adjacent bytes
// share a queued write, just like a paste, without raising the queue cap.
// Never append to a write already in progress or one awaiting a verdict.
func (in *paneInput) beginReplay() {
	in.mu.Lock()
	in.replayTail = &inputItem{} // distinct from any earlier queued write
	in.mu.Unlock()
}

func (in *paneInput) endReplay() {
	in.mu.Lock()
	in.replayTail = nil
	in.mu.Unlock()
}

// Record boundaries before the individual input events are lost to
// batching. A viewer stream read can itself contain several keys.
func (dst *inputItem) recordReplay(event *inputItem, codex bool) {
	dst.replayed = true
	b := event.data
	start := len(dst.data) - len(b)
	if codex && event.paste {
		dst.replayText = true
		return
	}
	if len(b) == 1 && b[0] == 0x1b {
		dst.pauses = append(dst.pauses, replayPause{start + 1, replayEscapeGap})
		dst.replayText = false
		return
	}
	if !codex || bytes.HasPrefix(b, []byte("\x1b[200~")) {
		return
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		// An arrow, focus report or terminal reply can end in a
		// printable byte. Skip the sequence, not the next stream key.
		if c == 0x1b && i+1 < len(b) && b[i+1] == '[' {
			i += 1 + csiTail(string(b[i+2:]))
			continue
		}
		if c == '\r' && dst.replayText {
			dst.pauses = append(dst.pauses, replayPause{start + i, replayCodexEnterGap})
		}
		dst.replayText = c >= ' ' && c != 0x7f
	}
}

// writeInput queues data for the child and returns at once. It never blocks, so
// it is safe on the main goroutine. It reports false when the data was dropped:
// the pane is closed or wedged. data is copied.
func (p *Pane) writeInput(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	return p.pushInput(&inputItem{data: append([]byte(nil), data...)})
}

// writeInputWait queues data and waits for it, at most sendWriteBound, and no
// longer than the pane stays open. It returns what became of the data, and the
// write's own error when it failed rather than stuck. On expiry the pane is
// marked wedged, so nothing is redelivered into it until the stuck write
// returns.
func (p *Pane) writeInputWait(data []byte) (childWrite, error) {
	return p.writeInputItemWait(&inputItem{data: data})
}

func (p *Pane) writeInputItemWait(it *inputItem) (childWrite, error) {
	it.done = make(chan struct{})
	if !p.pushInput(it) {
		return childNotReached, nil
	}
	timer := time.NewTimer(sendWriteBound)
	defer timer.Stop()
	select {
	case <-it.done:
		return it.outcome(), it.err
	case <-timer.C:
	case <-p.closingC():
	}
	return p.abandonInput(it)
}

// outcome reads a finished item. Call it after done is closed.
func (it *inputItem) outcome() childWrite {
	switch {
	case it.err == nil:
		return childWritten
	case it.n == 0:
		return childNotReached
	}
	return childPartial
}

// abandonInput ends a send's wait on it: still queued, it is taken back and
// nothing of it reaches the child; in the drain, it can no longer be recalled.
func (p *Pane) abandonInput(it *inputItem) (childWrite, error) {
	in := &p.input
	in.mu.Lock()
	for i, q := range in.q {
		if q == it {
			in.q = append(in.q[:i:i], in.q[i+1:]...)
			// Only a write stuck ahead of it can clear a wedge; with none, and
			// on a close, nothing stopped reading.
			begin := in.current != nil && !in.closed && in.markWedgedLocked()
			in.mu.Unlock()
			p.reportWedge(begin)
			return childNotReached, nil
		}
	}
	if in.current != it {
		in.mu.Unlock() // It finished as the bound expired.
		<-it.done
		return it.outcome(), it.err
	}
	begin := !in.closed && in.markWedgedLocked()
	in.mu.Unlock()
	p.reportWedge(begin)
	return childPartial, nil
}

// pushInput adds it to the queue and starts the drain if none is running.
func (p *Pane) pushInput(it *inputItem) bool {
	in := &p.input
	in.mu.Lock()
	if in.closed {
		in.mu.Unlock()
		return false
	}
	if in.replayTail != nil {
		codex := p.agentReader() == codexReader
		if n := len(in.q); it.done == nil && n > 0 && in.q[n-1] == in.replayTail {
			tail := in.replayTail
			tail.data = append(tail.data, it.data...)
			tail.recordReplay(it, codex)
			in.mu.Unlock()
			return true
		}
		it.recordReplay(it, codex)
		if it.done == nil {
			in.replayTail = it
		}
	}
	if len(in.q) >= inputQueueCap {
		begin := in.markWedgedLocked()
		in.dropped++
		in.mu.Unlock()
		p.reportWedge(begin)
		return false
	}
	in.q = append(in.q, it)
	start := !in.draining
	in.draining = true
	in.mu.Unlock()
	if start {
		go p.drainInput()
	}
	return true
}

// markWedgedLocked marks the pane wedged and reports whether this began a
// wedge. The caller holds in.mu and calls reportWedge after releasing it.
func (in *paneInput) markWedgedLocked() bool {
	begin := !in.wedged
	in.wedged = true
	return begin
}

// reportWedge is the one log line and the one operator notice of a wedge.
func (p *Pane) reportWedge(begin bool) {
	if !begin {
		return
	}
	LogWarn("input", "pane stopped reading its input; dropping input until it reads again",
		"pane", p.Name(), "queue_cap", inputQueueCap)
	p.reportEvent(AgentEvent{
		Type:   EventAgentStalled,
		Pane:   p.Name(),
		Detail: p.Name() + " stopped reading its input; keys and messages to it are not going in",
	})
}

// drainInput writes the queue in order and exits when it is empty. It is the
// only code that writes to a child, and at most one runs for a pane.
func (p *Pane) drainInput() {
	in := &p.input
	for {
		in.mu.Lock()
		if len(in.q) == 0 {
			in.draining = false
			in.mu.Unlock()
			return
		}
		it := in.q[0]
		in.q = in.q[1:]
		in.current = it
		in.mu.Unlock()

		ps := it.withheld
		if it.current != nil && !it.current() {
			it.err = errors.New("screen or operator input changed before the key")
		} else if ps != nil && (!time.Now().Before(ps.deadline) || !p.takePendingSubmit(ps)) {
			it.err = errors.New("the send is no longer waiting for Enter")
		} else {
			it.n, it.err = p.writeInputItem(it)
			// Only the drain knows the outcome if the caller stopped waiting.
			if ps != nil {
				if it.err != nil {
					p.finishUnsubmitted(ps, "the terminal did not take Enter")
				} else {
					p.reportWithheldDelivery(ps)
				}
			}
		}

		in.mu.Lock()
		in.current = nil
		wasWedged, dropped := in.wedged, in.dropped
		in.wedged, in.dropped = false, 0
		in.mu.Unlock()
		if it.done != nil {
			close(it.done)
		}
		if wasWedged {
			// No notice: the stuck write returning is the pane taking input
			// again. The counts are this wedge's record, keys and emulator
			// replies together because they arrive on one pipe.
			LogInfo("input", "pane reads its input again", "pane", p.Name(),
				"keys_and_replies_dropped", dropped)
			p.maybeDrainModalQueue() // Held mail goes in now.
		}
	}
}

// Wait in the single writer, after the PTY took the preceding bytes.
// Waiting while queueing would lose the gap on a slow child. A pause
// after Esc also covers a key that arrives just after replay ends.
func (p *Pane) writeInputItem(it *inputItem) (int, error) {
	// The hold can end between the last letter and Enter. A new writer
	// can also start in between. Only a successful replay write arms this
	// deadline. Other keys pass through without extending it.
	in := &p.input
	if !in.enterAfter.IsZero() && !time.Now().Before(in.enterAfter) {
		in.enterAfter = time.Time{}
	}
	if !in.enterAfter.IsZero() && !it.paste && it.current == nil && !bytes.HasPrefix(it.data, []byte("\x1b[200~")) {
		// Inside a replay, recordReplay already distinguished keys from
		// paste contents. Only a leading Enter can belong to the prior
		// write. An unheld stream read may also start with ordinary keys.
		i := bytes.IndexByte(it.data, '\r')
		if i == 0 || (i > 0 && !it.replayed && it.data[i-1] != 0x1b) {
			it.pauses = append([]replayPause{{offset: i}}, it.pauses...)
		}
	}
	written := 0
	for _, pause := range it.pauses {
		n, err := p.writeChild(it.data[written:pause.offset])
		written += n
		if err != nil {
			return written, err
		}
		delay := pause.delay
		if delay == 0 {
			delay = time.Until(in.enterAfter)
			in.enterAfter = time.Time{}
			if delay <= 0 {
				continue
			}
		}
		select {
		case <-p.closingC():
			if written < len(it.data) {
				return written, errInputClosed
			}
		case <-time.After(delay):
		}
	}
	if written == len(it.data) {
		return written, nil
	}
	n, err := p.writeChild(it.data[written:])
	if err == nil && it.replayText {
		in.enterAfter = time.Now().Add(replayCodexEnterGap)
	}
	return written + n, err
}

// writeChild writes data to the child's terminal, in chunks.
func (p *Pane) writeChild(data []byte) (int, error) {
	ptmx := p.ptyHandle()
	if ptmx == nil {
		return 0, errInputClosed
	}
	written := 0
	for len(data) > 0 {
		n := min(len(data), inputChunkSize)
		w, err := ptmx.Write(data[:n])
		written += w
		if err != nil {
			return written, err
		}
		data = data[n:]
	}
	return written, nil
}

// closeInput ends the pane's input: what is queued is dropped, so no byte is
// written after a close, and senders waiting on it are released. A write
// already in progress cannot be recalled.
func (p *Pane) closeInput() {
	in := &p.input
	in.mu.Lock()
	in.closed = true
	q := in.q
	in.q = nil
	in.mu.Unlock()
	for _, it := range q {
		it.err = errInputClosed
		if it.done != nil {
			close(it.done)
		}
	}
}

// inputWedged reports that nothing should be sent into the pane yet: a write is
// stuck, or the pane is closing.
func (p *Pane) inputWedged() bool {
	in := &p.input
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.wedged || in.closed
}

// awaitInputDrained waits until everything queued has been written, at most d,
// and reports whether it was. For code that must know the bytes went out.
func (p *Pane) awaitInputDrained(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		p.input.mu.Lock()
		idle := len(p.input.q) == 0 && p.input.current == nil
		p.input.mu.Unlock()
		if idle {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// closingC returns the channel closed when the pane starts closing.
func (p *Pane) closingC() <-chan struct{} {
	p.closingOnce.Do(func() { p.closingCh = make(chan struct{}) })
	return p.closingCh
}

// isClosing reports that the pane has started closing.
func (p *Pane) isClosing() bool {
	select {
	case <-p.closingC():
		return true
	default:
		return false
	}
}

// ptyHandle reads the PTY field. Teardown clears it off the main goroutine, so
// code outside sendMu reads it here. ptyMu is a leaf lock: resize calls this
// holding the emulator's lock and renderMu, and nothing waits under ptyMu.
func (p *Pane) ptyHandle() xpty.Pty {
	p.ptyMu.Lock()
	defer p.ptyMu.Unlock()
	return p.ptmx
}

// hasPTY reports whether the pane still has a PTY.
func (p *Pane) hasPTY() bool { return p.ptyHandle() != nil }

// markClosing tells a send in flight that the pane is going, and ends its
// input. It is safe to call twice, and it never blocks.
func (p *Pane) markClosing() {
	p.closingC()
	p.closedOnce.Do(func() { close(p.closingCh) })
	p.closeInput()
}
