package tui

import "time"

// The first draft after resume can remain visible for seconds after
// Enter. Confirmation shares the launch budget, even for a direct send.
const codexWakeConfirm = 10 * time.Second

type codexWakeProof struct {
	until time.Time
	cut   chan struct{}
}

// beginCodexProofLocked runs under sendMu and mu. A waking queue already
// carries its own deadline. Otherwise the first submitted message gets
// the remaining startup time, whether sent directly or released from a hold.
func (p *Pane) beginCodexProofLocked(m QueuedMessage) *codexWakeProof {
	until := m.codexWakeUntil
	if until.IsZero() && m.Enter && !m.Clear {
		until = p.firstCodexSendUntil
	}
	if until.IsZero() || p.agentReader() != codexReader || !time.Now().Before(until) {
		return nil
	}
	p.wakeProof = &codexWakeProof{until: until, cut: make(chan struct{})}
	return p.wakeProof
}

// A control command needs the send lock, but never needs to wait for
// proof. The sender finishes the paste and Enter before it observes cut.
func (p *Pane) cutWakeProof() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wakeProof == nil {
		return false
	}
	select {
	case <-p.wakeProof.cut:
	default:
		close(p.wakeProof.cut)
	}
	return true
}

// Once the write succeeds, a withdrawal can answer. Keep the receipt
// and heldTyping until the sender has judged the screen.
func (p *Pane) wakeBodyWritten() {
	p.mu.Lock()
	// A deferred write keeps the first-send opportunity for its release.
	p.firstCodexSendUntil = time.Time{}
	if p.agentReleaseDone != nil { // A direct send has no withdrawal waiter.
		close(p.agentReleaseDone)
		p.agentReleaseDone = nil
	}
	p.mu.Unlock()
}

// Return true for an interruption. The caller takes a final sample
// through the same proof checks as every other sample.
func (w *codexWakeProof) interrupted(p *Pane, tick <-chan time.Time) bool {
	select {
	case <-w.cut:
	case <-p.closingC():
	case <-p.eventQuit:
	case <-tick:
		return false
	}
	return true
}

func (w *codexWakeProof) stopped(p *Pane) bool {
	select {
	case <-w.cut:
	case <-p.closingC():
	case <-p.eventQuit:
	default:
		return false
	}
	return true
}

// A cropped echo may permit the first Enter but cannot prove that the
// entire unattended draft still belongs to this send.
func (p *Pane) wakeDraftMatches(f agentFrame, text string) bool {
	return f.box && !f.dialog && !p.dialogLatched() && !f.busy && !f.codexScrolled &&
		codexReader.matchesUntakenDraft(f.paddedRows, text)
}
