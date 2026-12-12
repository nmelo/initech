package cmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// Run Cobra through an isolated socket. Only the running window knows which
// pane owns the connection. Record every report and every durable move.
func TestDeliverLead(t *testing.T) {
	for _, tc := range []struct {
		name, agent, state, flags string
		lead, verdict, reason     string
		wantTargets, wantLine     string
		exit                      int
	}{
		{"live", "eng1", "in_progress", "", "lead1", "", "", "lead1", "reported to lead1", 0},
		{"unmapped", "eng1", "in_progress", "", "", "", "", "super", "super", 0},
		{"oldWindow", "eng1", "in_progress", "", "", "", "", "super", "-> super;", 0},
		{"namesSuper", "eng1", "in_progress", "", "super", "", "", "super", "-> super;", 0},
		{"explicit", "eng1", "in_progress", "--to qa1", "lead1", "", "", "qa1", "-> qa1;", 0},
		{"explicitFail", "eng1", "in_progress", "--fail --to qa1", "lead1", "", "", "qa1", "-> qa1;", 0},
		{"explicitRefused", "eng1", "in_progress", "--to lead1", "lead1", "", "queue full", "lead1", "NOT sent to lead1", 1},
		{"fail", "eng1", "in_progress", "--fail", "lead1", "", "", "super", "FAILED", 0},
		{"qaFail", "qa1", "in_qa", "--verdict FAIL", "lead1", "", "", "super", "FAIL", 0},
		{"qaPass", "qa1", "in_qa", "--verdict PASS", "lead2", "", "", "lead2", "reported to lead2", 0},
		{"asOverride", "qa1", "in_progress", "--as eng1", "lead2", "", "", "lead2", "reported to lead2", 0},
		{"forced", "pm", "ready_for_qa", "--report", "lead1", "", "", "lead1", "reported to lead1", 0},
		{"silent", "pm", "ready_for_qa", "", "lead1", "", "", "", "no report", 0},
		{"suspended", "eng1", "in_progress", "", "lead1", "", "lead1 is suspended", "lead1 super", "reported to super: lead1 is suspended", 0},
		{"stopped", "eng1", "in_progress", "", "lead1", "", "lead1 is stopped", "lead1 super", "reported to super: lead1 is stopped", 0},
		{"missing", "eng1", "in_progress", "", "lead1", "", "lead1 is missing", "lead1 super", "reported to super: lead1 is missing", 0},
		{"refused", "eng1", "in_progress", "", "lead1", "", "queue full", "lead1 super", "reported to super: lead1", 0},
		{"emptyRefusal", "eng1", "in_progress", "", "lead1", "", "", "lead1 super", "reported to super: lead1", 0},
		{"bothRefuse", "eng1", "in_progress", "", "lead1", "", "queue full", "lead1 super", "NOT sent to super", 1},
		{"unconfirmed", "eng1", "in_progress", "", "lead1", tui.DeliveryUnconfirmed, "", "lead1", "unconfirmed", 2},
		{"held", "eng1", "in_progress", "", "lead1", tui.DeliveryHeld, "", "lead1", "receipt R1", 0},
		{"deferred", "eng1", "in_progress", "", "lead1", tui.DeliveryDeferred, "", "lead1", "receipt R1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubBdFns(t)
			resetDeliverFlags(t)
			t.Setenv("INITECH_AGENT", tc.agent)
			t.Setenv(tui.PaneKeyEnv, "fixture")
			old := bdBeadImplementerFn
			t.Cleanup(func() { bdBeadImplementerFn = old })
			bdBeadImplementerFn = func(string) (string, error) { return "eng1", nil }
			bdShowBeadFn = func(string) (string, string, string, error) {
				assignee := tc.agent
				if tc.name == "asOverride" {
					assignee = "eng1"
				}
				return "Hand it off", assignee, tc.state, nil
			}
			writes := 0
			bdUpdateBeadFn = func(string, beadWrite) error { writes++; return nil }
			fake := startWatchFake(t, func(r tui.IPCRequest) tui.IPCResponse {
				switch r.Action {
				case "deliver_lead":
					if tc.name == "oldWindow" {
						return tui.IPCResponse{Error: `unknown action "deliver_lead"`}
					}
					return tui.IPCResponse{OK: true, Data: tc.lead}
				case "send":
					if r.Target == tc.lead {
						if tc.reason != "" || tc.name == "emptyRefusal" {
							return tui.IPCResponse{Error: tc.reason}
						}
						if tc.verdict != "" {
							return tui.IPCResponse{OK: true, Delivery: tc.verdict, Data: "pending (receipt R1)"}
						}
					}
					if tc.name == "bothRefuse" && r.Target == "super" {
						return tui.IPCResponse{Error: "super stopped"}
					}
					return tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}
				}
				return tui.IPCResponse{OK: true}
			})
			var out bytes.Buffer
			rootCmd.SetOut(&out)
			rootCmd.SetErr(&out)
			rootCmd.SetArgs(append([]string{"deliver", "demo-1", "-m", "proof"}, strings.Fields(tc.flags)...))
			defer rootCmd.SetArgs(nil)
			err := rootCmd.Execute()
			var targets []string
			lookups := 0
			for _, r := range fake.requests() {
				switch r.Action {
				case "deliver_lead":
					lookups++
					if r.PaneKey != "fixture" || r.Target != "" || r.From != "" {
						t.Error("lookup must carry the pane proof and no claimed agent")
					}
				case "send":
					targets = append(targets, r.Target)
					wantGuard := r.Target != "super" && !strings.Contains(tc.flags, "--to")
					if r.LeadReport != wantGuard {
						t.Errorf("lead guard for %q = %v, want %v", r.Target, r.LeadReport, wantGuard)
					}
					if r.Host != "" || !r.Enter || !strings.Contains(r.Text, "demo-1:") || !strings.Contains(r.Text, "proof") {
						t.Errorf("report lost its text or Enter: %q", r.Text)
					}
					if r.Target == "super" && tc.reason != "" && (!strings.Contains(r.Text, tc.reason) || !strings.Contains(r.Text, tc.lead) || strings.Contains(r.Text, "\n")) {
						t.Errorf("fallback needs one line with the lead and cause: %q", r.Text)
					}
				}
			}
			wantLookups := 1
			if strings.Contains(tc.flags, "--to") || strings.Contains(tc.flags, "--fail") || tc.name == "qaFail" || tc.name == "silent" {
				wantLookups = 0
			}
			if strings.Join(targets, " ") != tc.wantTargets || writes != 1 || lookups != wantLookups ||
				v69Exit(err) != tc.exit || !strings.Contains(out.String(), tc.wantLine) {
				t.Fatalf("sends %v, want [%s], writes %d, lookups %d, exit %d, err %v, output %q", targets, tc.wantTargets, writes, lookups, v69Exit(err), err, out.String())
			}
			if tc.name == "bothRefuse" && (!strings.Contains(err.Error(), "queue full") || !strings.Contains(err.Error(), "super stopped")) {
				t.Fatalf("manual recovery needs both reasons: %v", err)
			}
			if tc.exit == 1 && !strings.Contains(err.Error(), "Run: initech send "+targets[len(targets)-1]+" ") {
				t.Fatalf("missing recovery: %v", err)
			}
			if tc.exit == 2 && (!strings.Contains(err.Error(), tc.lead) || strings.Contains(out.String(), "reported to")) {
				t.Fatalf("unconfirmed result: %v, %s", err, out.String())
			}
		})
	}
}

func TestDeliverLeadTransport(t *testing.T) {
	for _, at := range []string{"lookup", "lead", "super"} {
		t.Run(at, func(t *testing.T) {
			t.Setenv(tui.PaneKeyEnv, "")
			var targets []string
			call := func(r tui.IPCRequest) (*tui.IPCResponse, error) {
				if r.Action == "deliver_lead" {
					if at == "lookup" {
						return nil, errors.New("connection lost")
					}
					return &tui.IPCResponse{OK: true, Data: "lead1"}, nil
				}
				targets = append(targets, r.Target)
				if r.Target == "lead1" || at == "super" {
					return nil, errors.New("connection\nlost")
				}
				return &tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}, nil
			}
			req := tui.IPCRequest{Action: "send", Target: "super", Text: "report\r\nwith  proof", Enter: true}
			_, reason, err := sendDeliveryReport(call, &req, true)
			want := "lead1 super"
			if at == "lookup" {
				want = "super"
			}
			if strings.Join(targets, " ") != want || req.Target != "super" || req.LeadReport || (err != nil) != (at == "super") ||
				!strings.Contains(reason, "connection lost") || req.Text != "report with  proof ("+reason+")" {
				t.Fatalf("targets %v, report %q, cause %q, error %v", targets, req.Text, reason, err)
			}
		})
	}
}
