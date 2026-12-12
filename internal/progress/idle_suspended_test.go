package progress

import (
	"testing"
	"time"
)

func TestIdleOwner_SuspensionCountsFromThePark(t *testing.T) {
	b := Bead{ID: "fx-a", Status: "in_progress", Assignee: "eng1", OwnerIdle: 20 * time.Minute}
	if !IdleOwner(b, "suspended", idleRule()) || IdleOwner(b, "dead", idleRule()) {
		t.Error("a suspended agent at threshold counts, an exited agent does not")
	}
	b.OwnerIdle -= time.Second
	if IdleOwner(b, "suspended", idleRule()) {
		t.Error("early suspension warning")
	}
}

// A legal role can resemble a bead ID. Only the other target can end the wait.
func TestIdleOwner_AgentTokenIsNotAClosingBead(t *testing.T) {
	b := Bead{ID: "fx-a", Status: "waiting", OwnerIdle: time.Hour}
	b.WaitComments = []Comment{wc(0, "WAIT: agent:fx-review")}
	closed := map[string]string{"fx-review": "closed"}
	b.Wait = Judge(b, closed, w0, nil)
	if b.Wait.Over || b.IdleAgent() != "fx-review" || !b.IdleWork("idle", idleRule()) || IdleOwner(b, "idle", idleRule()) {
		t.Errorf("an agent-only wait should alert without ending or adding an owner: %+v", b.Wait)
	}
	b.WaitComments = append(b.WaitComments, wc(1, "WAIT: agent:fx-review to check fx-b"))
	b.Wait = Judge(b, closed, w0, nil)
	if b.Wait.Over || b.Wait.Target.Name != "fx-b" || b.IdleAgent() != "fx-review" {
		t.Errorf("wait lost its target: %+v", b.Wait)
	}
	closed["fx-b"] = "closed"
	b.Wait = Judge(b, closed, w0, nil)
	if !b.Wait.Over || b.IdleWork("idle", idleRule()) {
		t.Errorf("closed target still flags work: %+v", b.Wait)
	}
}
