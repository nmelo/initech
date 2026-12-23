package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/schedule"
)

// Read the child's bytes, independently of the scheduler's record. A blank
// OpenCode screen accepts the paste but gives no proof that it was submitted.
func cronWriter(t *testing.T, name, kind string) (*Pane, func() string) {
	t.Helper()
	p, _, typed := dndPane(t, name)
	p.agentType, p.noBracketedPaste = kind, true
	p.receipts = newReceiptBook()
	return p, typed
}

func cronLast(t *testing.T, tui *TUI) string {
	t.Helper()
	reply := cronIPC(t, tui, IPCRequest{Action: "cron_list"})
	var rows []CronListing
	if err := json.Unmarshal([]byte(reply.Data), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("cron list: %+v (%v)", reply, err)
	}
	return rows[0].LastResult
}

const cronUnconfirmed = "not confirmed: " + openCodeUncheckedReason

func TestCronVerdictOneShot(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		logs := captureLogs(t)
		target, body := cronWriter(t, "qa1", config.AgentTypeOpenCode)
		owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
		super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
		tui, clk := cronTUI(t, target, owner, super)
		addDated(t, tui, false)
		due := clockAt(9, 3, 31)
		tui.sched.step(clk, due)
		tui.sched.step(clk, due.Add(time.Second))
		tui.sched = newRigScheduler(tui.sched.root, tui, clk.now)
		tui.sched.step(clk, due.Add(time.Minute))
		synctest.Wait()
		want := "[from initech] schedule o1 to qa1: sent at 03:31, " + cronUnconfirmed + "; peek qa1 before sending it again"
		if strings.Count(body(), "[from eng1, schedule o1] open") != 1 || strings.Count(lines(), want) != 1 ||
			strings.Count(lines(), "[from initech]") != 1 || alerts() != "" || !strings.Contains(logs.String(), cronUnconfirmed) {
			t.Errorf("target %q, owner %q, super %q, want one send and one owner warning %q", body(), lines(), alerts(), want)
		}
		if f, err := schedule.Load(oncePath(tui.sched)); err != nil || len(f.Jobs)+len(f.Unconfirmed) != 0 {
			t.Fatalf("after handoff: %+v %v", f, err)
		}
	})
}

func TestCronVerdictRecurring(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		target, body := cronWriter(t, "qa1", config.AgentTypeOpenCode)
		owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
		super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
		tui, clk := cronTUI(t, target, owner, super)
		if r := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{To: "qa1", Every: "1m", Message: "pulse"})); !r.OK {
			t.Fatal(r.Error)
		}
		step := func(minute int, result string, count int) {
			t.Helper()
			tui.sched.step(clk, clockAt(4, 9, minute))
			synctest.Wait()
			if last := cronLast(t, tui); last != result || strings.Count(lines(), "schedule s1 to qa1: sent at ") != count || alerts() != "" {
				t.Errorf("minute %d: last %q, owner %q, super %q, want %q and %d warnings", minute, last, lines(), alerts(), result, count)
			}
		}
		step(1, cronUnconfirmed, 1)
		tui.sched = newRigScheduler(tui.sched.root, tui, clk.now)
		step(2, cronUnconfirmed, 1)
		step(3, cronUnconfirmed, 1)
		target.agentType = config.AgentTypeGeneric
		step(4, "sent, no delivery check", 1)
		target.agentType = config.AgentTypeOpenCode
		step(5, cronUnconfirmed, 1)
		confirmed, _, typed := confirmingPane(t, "qa1")
		tui.panes[0] = confirmed
		step(6, "delivered", 1)
		tui.panes[0] = target
		step(7, cronUnconfirmed, 2)
		const msg = "[from eng1, schedule s1] pulse"
		if strings.Count(body(), msg) != 6 || strings.Count(typed(), msg) != 1 {
			t.Fatalf("want one paste per slot: %q %q", body(), typed())
		}
	})
}

func TestCronVerdictFallback(t *testing.T) {
	for _, state := range []string{"self", "absent", "stopped", "suspended"} {
		t.Run(state, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				target, body := cronWriter(t, "qa1", config.AgentTypeOpenCode)
				super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
				owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
				tui, clk := cronTUI(t, target, super)
				from := "eng1"
				switch state {
				case "self":
					from = "qa1"
				case "stopped", "suspended":
					owner.alive, owner.suspended = false, state == "suspended"
					tui.appendPane(owner)
				}
				if r := cronIPC(t, tui, cronAddReq(from, CronAddRequest{To: "qa1", Every: "1m", Message: "pulse"})); !r.OK {
					t.Fatal(r.Error)
				}
				tui.sched.step(clk, clockAt(4, 9, 1))
				synctest.Wait()
				want := "schedule s1 to qa1: sent at 09:01, " + cronUnconfirmed + "; peek qa1 before sending it again"
				if strings.Count(alerts(), want) != 1 || lines() != "" || owner.QueuedMessageCount() != 0 ||
					strings.Count(body(), "pulse") != 1 || strings.Contains(body(), "[from initech]") {
					t.Fatalf("target %q, owner %q, super %q, want only super warned", body(), lines(), alerts())
				}
			})
		})
	}
}

func TestCronVerdictWarningRestart(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		target, body := cronWriter(t, "qa1", config.AgentTypeOpenCode)
		tui, clk := cronTUI(t, target)
		addDated(t, tui, false)
		tui.sched.step(clk, clockAt(9, 3, 31))
		if f, err := schedule.Load(oncePath(tui.sched)); err != nil || len(f.Unconfirmed) != 1 || len(f.Jobs) != 0 {
			t.Errorf("after refusal, want only a receipt: %+v %v", f, err)
		}
		owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
		tui.appendPane(owner)
		tui.sched.step(clk, clockAt(9, 3, 32))
		synctest.Wait()
		if lines() != "" {
			t.Fatal("retried the warning on a tick")
		}
		for range 2 {
			tui.sched = newRigScheduler(tui.sched.root, tui, clk.now)
			tui.sched.step(clk, clockAt(9, 3, 33))
		}
		synctest.Wait()
		if strings.Count(body(), "schedule o1] open") != 1 || strings.Count(lines(), "schedule o1 to qa1: sent at 03:31, "+cronUnconfirmed) != 1 {
			t.Fatalf("want original warning once, no replay: target %q, owner %q", body(), lines())
		}
	})
}

func TestCronVerdictClaimFailure(t *testing.T) {
	s, h, clk := schedRig(t, clockAt(4, 9, 0), schedule.Job{Owner: "eng1", To: "qa1", At: "09:01", Message: "pulse"})
	s.step(clk, clk.now())
	dir := filepath.Dir(s.path)
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.step(clk, clockAt(4, 9, 1))
	if sent, _ := h.snap(); len(sent) != 0 {
		t.Errorf("sent without saving the claim: %q", sent)
	}
	if err := os.Rename(dir, dir+".blocked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".saved", dir); err != nil {
		t.Fatal(err)
	}
	s.step(clk, clk.now())
	newRigScheduler(s.root, h, clk.now).step(clk, clk.now())
	if sent, _ := h.snap(); len(sent) != 1 {
		t.Fatalf("want one send after recovery, got %q", sent)
	}
}

func TestCronVerdictHeld(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, typed := cronWriter(t, "qa1", config.AgentTypeGeneric)
		owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
		super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
		tui, clk := cronTUI(t, p, owner, super)
		p.startDND()
		if r := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{To: "qa1", Every: "1m", Message: "pulse"})); !r.OK {
			t.Fatal(r.Error)
		}
		tui.sched.step(clk, clockAt(4, 9, 1))
		q := dndQueue(p)
		if last := cronLast(t, tui); len(q) != 1 || q[0].From != "eng1" || !dndLineIs(last, "qa1", "0 messages ahead") || typed() != "" {
			t.Errorf("held: queue %+v, result %q, writes %q", q, last, typed())
		}
		p.endDND(time.Now())
		synctest.Wait()
		if strings.Count(typed(), "schedule s1] pulse") != 1 || lines() != "" || alerts() != "" {
			t.Fatalf("after release: target %q, owner %q, super %q", typed(), lines(), alerts())
		}
	})
}

func TestCronVerdictWithheld(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, 300*time.Millisecond)
		f := &pkinFake{body: "[from eng1, schedule s1] pulse", shows: "❯ ", after: "❯ ", takes: func(int) bool { return true }}
		p, events := pkinSendRig(t, f)
		owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
		super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
		tui, clk := cronTUI(t, p, owner, super)
		if r := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{To: p.name, Every: "1m", Message: "pulse"})); !r.OK {
			t.Fatal(r.Error)
		}
		tui.sched.step(clk, clockAt(4, 9, 1))
		synctest.Wait()
		writes, _, _ := f.stream()
		if last := cronLast(t, tui); !strings.HasPrefix(last, "held: ") || !strings.Contains(last, notSeenYet) || lines() != "" || alerts() != "" ||
			strings.Count(writes, f.body) != 1 || f.enters.Load() != 0 {
			t.Errorf("result %q, writes %q, owner %q, super %q", last, writes, lines(), alerts())
		}
		p.endRemovedBoxText()
		synctest.Wait()
		var reports []string
		for len(events) > 0 {
			if e := <-events; e.From == "eng1" && e.ToSender != "" {
				reports = append(reports, e.ToSender)
			}
		}
		if len(reports) != 1 || !strings.Contains(reports[0], "not submitted") {
			t.Fatalf("want only the resolver's report to the owner, got %q", reports)
		}
	})
}

func TestCronVerdictNativeQueueAndSteer(t *testing.T) {
	for _, screen := range []string{"local-codex-before-tool", "local-codex-after-tool"} {
		t.Run(screen, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				const msg = "[from eng1, schedule s1] pulse"
				busy := agentCapture(t, "qa3-codex-e7-solid")
				_, p, child := agentCaptureRig(t, "codex", busy)
				child.shows = strings.Replace(busy, "› Ask Codex to do anything", "› "+msg, 1)
				after := agentCapture(t, screen)
				after = strings.Replace(after, "QA-M12: also run `echo QA-M12 >> marks.txt`", msg, 1)
				child.after = strings.Replace(after, "QA-M12: also run echo QA-M12 >> marks.txt", msg, 1)
				owner, lines := cronWriter(t, "eng1", config.AgentTypeGeneric)
				super, alerts := cronWriter(t, "super", config.AgentTypeGeneric)
				tui, clk := cronTUI(t, p, owner, super)
				if r := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{To: p.name, Every: "1m", Message: "pulse"})); !r.OK {
					t.Fatal(r.Error)
				}
				tui.sched.step(clk, clockAt(4, 9, 1))
				synctest.Wait()
				writes, _, _ := child.stream()
				if last := cronLast(t, tui); last != "delivered" || strings.Count(writes, msg) != 1 || child.enters.Load() != 1 || lines() != "" || alerts() != "" {
					t.Fatalf("result %q, writes %q, owner %q, super %q", last, writes, lines(), alerts())
				}
			})
		})
	}
}

// Inject a verdict at the host boundary for outcomes a current local pane
// cannot produce, including a missing verdict from an older sender.
type cronVerdictHost struct {
	*fakeScheduleHost
	verdict SendVerdict
}

func (h *cronVerdictHost) deliver(to, text, from string) SendVerdict {
	h.fakeScheduleHost.deliver(to, text, from)
	return h.verdict
}

func TestCronVerdictOutcomes(t *testing.T) {
	s, host, clk := schedRig(t, clockAt(4, 9, 0), schedule.Job{Owner: "eng1", To: "qa1", Every: "1m", Command: "exit 3"})
	h := &cronVerdictHost{fakeScheduleHost: host}
	s.host = h
	s.runLine = func(context.Context, string, string) (string, int, error) { return "", 3, nil }
	for i, c := range []struct {
		verdict  SendVerdict
		result   string
		warnings int
	}{
		{SendVerdict{}, "not confirmed: no delivery confirmation", 1},
		{SendVerdict{Outcome: DeliveryDeferred}, "held: a dialog is open", 1},
		{SendVerdict{Outcome: DeliveryDeferred, Reason: StuckInputDeferral}, "held: " + StuckInputDeferral, 1},
		{SendVerdict{Outcome: DeliveryNotDelivered, Reason: "stopped"}, "not delivered: stopped", 1},
		{SendVerdict{Outcome: "future", Reason: "unknown"}, "not confirmed: unknown", 1},
		{SendVerdict{Outcome: DeliverySteered}, "delivered", 1},
		{SendVerdict{Outcome: DeliveryUnconfirmed, Reason: "no echo"}, "not confirmed: no echo", 2},
		{SendVerdict{Outcome: DeliveryQueued}, "delivered", 2},
		{SendVerdict{Outcome: DeliveryUnconfirmed, Reason: "no echo"}, "not confirmed: no echo", 3},
	} {
		h.verdict = c.verdict
		s.step(clk, clockAt(4, 9, i+1))
		got, _ := host.snap()
		all := strings.Join(got, "\n")
		if result := reload(t, s).Jobs[0].LastResult; result != c.result+"; exited 3" ||
			strings.Count(all, "qa1|eng1|") != i+1 || strings.Count(all, "eng1|initech|") != c.warnings {
			t.Fatalf("slot %d, verdict %+v: result %q, sends %q", i+1, c.verdict, result, got)
		}
	}
}
