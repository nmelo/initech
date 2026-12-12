package tui

import (
	"bytes"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
)

// A send owns the composer from its first byte through the submit verdict.
// Queue only operator input here. The emulator must still answer terminal
// queries, and the send must still be able to type its own keys.
type operatorHold struct {
	mu   sync.Mutex
	on   bool
	held []operatorItem
}

// Exactly one of key, mouse, raw and call is set. App keys and viewer
// pastes need their normal checks and verdict, so they keep their place
// with a call. Clicks and focus reports wait in order without being typing.
type operatorItem struct {
	typing        bool
	answersDialog bool
	key           uv.KeyEvent
	mouse         uv.MouseEvent
	raw           []byte
	paste         bool // Embedded CRs are paste content, not Enter keys.
	call          func()
}

// operatorInput runs on the main loop or a viewer stream. A held key only
// appends. No send lock, emulator call or PTY write under the hold during
// replay. The stream and paste buffers are reused as soon as we return.
func (p *Pane) operatorInput(it operatorItem) {
	h := &p.opHold
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.on {
		if it.typing {
			p.noteTyping()
		}
		it.raw = bytes.Clone(it.raw)
		h.held = append(h.held, it)
		return
	}
	if it.typing {
		p.noteOperatorKey()
	}
	p.writeOperatorItem(it)
}

func (p *Pane) writeOperatorItem(it operatorItem) {
	// Only a forwarded local key or click retires the dialog latch.
	// A still-held answer cannot have dismissed the dialog.
	if it.answersDialog {
		p.noteOperatorInput()
	}
	switch {
	case it.key != nil:
		p.emu.SendKey(it.key)
	case it.mouse != nil:
		p.emu.SendMouse(it.mouse)
	case it.call != nil:
		it.call()
	case it.paste:
		p.pushInput(&inputItem{data: bytes.Clone(it.raw), paste: true})
	default:
		p.writeInput(it.raw)
	}
}

// heldOperatorCall is for off-main callers only. During a send its owner
// runs fn under sendMu at the right position in the input stream. Otherwise
// the caller takes sendMu as usual. The caller records the edit when it
// writes, since a key refused at a trust prompt cannot change the box.
func (p *Pane) heldOperatorCall(fn func() SendVerdict) (SendVerdict, bool) {
	return p.heldInputCall(true, fn)
}

// Scripted keys wait in the same FIFO without starting a typing pause.
func (p *Pane) heldInputCall(typing bool, fn func() SendVerdict) (SendVerdict, bool) {
	h := &p.opHold
	h.mu.Lock()
	if typing {
		p.noteTyping()
	}
	if !h.on {
		h.mu.Unlock()
		return SendVerdict{}, false
	}
	done := make(chan SendVerdict, 1)
	h.held = append(h.held, operatorItem{call: func() { done <- fn() }})
	h.mu.Unlock()
	return <-done, true
}

// Caller holds sendMu. A viewer paste replayed inside the hold goes
// through the same send path and leaves the rest of the FIFO to its owner.
func (p *Pane) holdOperatorInput() (release func()) {
	h := &p.opHold
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.on {
		return func() {}
	}
	h.on = true
	return p.releaseOperatorInput
}

// Keep accepting new keys while replaying a batch. In particular a blocked
// app key must never make the main goroutine wait on its write verdict.
func (p *Pane) releaseOperatorInput() {
	h := &p.opHold
	h.mu.Lock()
	// An Enter arriving during replay can follow text from the previous
	// batch. Keep the same replay until we stop accepting held keys.
	if len(h.held) > 0 {
		p.input.beginReplay()
	}
	for len(h.held) > 0 {
		batch := h.held
		h.held = nil
		h.mu.Unlock()
		for _, it := range batch {
			if it.typing {
				p.operatorKeys.Add(1)
			}
			p.writeOperatorItem(it)
			if it.key != nil || it.mouse != nil {
				p.awaitEncodedInput()
			}
		}
		h.mu.Lock()
	}
	p.input.endReplay()
	h.on = false
	h.mu.Unlock()
}

// SendKey and SendMouse return when responseLoop reads the encoding,
// just before it queues it. An empty io.Pipe write waits for the next
// read without sending a byte. This keeps the next direct write behind
// the encoded one, including when readLoop delivers a late Enter.
func (p *Pane) awaitEncodedInput() {
	_, _ = p.emu.InputPipe().Write(nil)
}
