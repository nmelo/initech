package tui

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/nmelo/initech/internal/config"
)

// A real peer PID proves the pane, even when the request, environment and
// bead name a different agent. Neither the caller's folder nor --as picks
// the route. An old window does not recognize this read-only request.
func TestDeliverLeadIdentity(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("needs Unix peer credentials")
	}
	dir, err := os.MkdirTemp("", "lead")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "initech.yaml")
	const cfg = "project: demo\nroot: .\nroles: [eng1, qa1, lead1, lead2, super]\nleads: {eng1: lead1, qa1: lead2, lead1: lead2}\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("INITECH_AGENT", "eng1")
	for _, tc := range []struct{ owner, want string }{
		{"eng1", "lead1"}, {"qa1", "lead2"}, {"lead2", ""}, {"outside", ""}, {"noProject", ""},
	} {
		t.Run(tc.owner, func(t *testing.T) {
			caller := testPane(tc.owner)
			if tc.owner != "outside" {
				caller.pid = os.Getpid()
			}
			app := newTestTUI(caller)
			d := &Daemon{panes: []*Pane{caller}}
			if tc.owner == "outside" {
				// Pin a terminal even when the test runner is inside a rig.
				app.probeCommand, d.probeCommand = callerIs(""), callerIs("")
			}
			if tc.owner != "noProject" {
				app.project, d.project = project, project
			}
			for _, host := range []IPCHost{app, d} {
				client, err := net.Dial("unix", ln.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				server, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				dispatchIPC(host, server, IPCRequest{Action: "deliver_lead", From: "eng1", For: "eng1", Target: "eng1"}, nil)
				server.Close()
				var resp IPCResponse
				if err := json.NewDecoder(client).Decode(&resp); err != nil || !resp.OK || resp.Data != tc.want {
					t.Errorf("%T replied %+v, %v, want direct lead %q", host, resp, err, tc.want)
				}
			}
		})
	}
}

// Check at send time. A lead that went to sleep after the lookup must
// receive neither a wake nor queued mail. An ordinary send is unchanged.
func TestDeliverLeadSend(t *testing.T) {
	for _, state := range []string{"live", "suspended", "stopped", "missing", "remote", "ambiguous", "oldCommand"} {
		t.Run(state, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				lead, _, typed := dndPane(t, "lead1")
				super, _, superText := dndPane(t, "super")
				app := newTestTUI(super)
				app.project = &config.Project{Leads: map[string]string{"eng1": "lead1"}}
				wakes := 0
				app.paneSpawner = func(PaneConfig, int, int) (*Pane, error) {
					wakes++
					return nil, errors.New("test refuses to start a process")
				}
				switch state {
				case "missing":
				case "remote":
					app.panes = append(app.panes, &mockPaneView{name: "lead1", host: "other", alive: true})
				default:
					lead.suspended = state == "suspended"
					lead.alive = !lead.suspended && state != "stopped"
					app.panes = append(app.panes, lead)
					if state == "ambiguous" {
						app.panes = append(app.panes, testPane("lead1"))
					}
				}
				var req IPCRequest
				if err := json.Unmarshal([]byte(`{"action":"send","target":"lead1","lead_report":true,"from":"eng1","text":"ready for QA","enter":true}`), &req); err != nil {
					t.Fatal(err)
				}
				if state == "oldCommand" {
					req = IPCRequest{Action: "send", Target: "super", From: "eng1", Text: "ready for QA", Enter: true}
				}
				conn := &dispatchConn{}
				dispatchIPC(app, conn, req, nil)
				got := decodeDispatchResponse(t, conn)
				synctest.Wait()
				if state == "live" || state == "oldCommand" {
					want, other := typed(), superText()
					if state == "oldCommand" {
						want, other = other, want
					}
					if !got.OK || !strings.Contains(want, req.Text) || other != "" {
						t.Fatalf("reply %+v, lead %q, super %q", got, typed(), superText())
					}
					return
				}
				why := state
				if state == "remote" {
					why = "missing"
				}
				if got.OK || got.Error != "lead1 is "+why || wakes != 0 || lead.QueueLen() != 0 || typed() != "" || superText() != "" {
					t.Fatalf("reply %+v, wakes %d, queued %d, lead %q, super %q", got, wakes, lead.QueueLen(), typed(), superText())
				}
			})
		})
	}
}

// A missing local lead must not take serve's automatic forwarding path.
func TestDeliverLeadServe(t *testing.T) {
	for _, state := range []string{"missing", "stopped", "suspended"} {
		t.Run(state, func(t *testing.T) {
			d := &Daemon{serve: true}
			if state != "missing" {
				p := testPane("lead1")
				p.alive = false
				p.suspended = state == "suspended"
				d.panes = []*Pane{p}
			}
			var req IPCRequest
			if err := json.Unmarshal([]byte(`{"action":"send","target":"lead1","lead_report":true,"text":"ready"}`), &req); err != nil {
				t.Fatal(err)
			}
			conn := &dispatchConn{}
			dispatchIPC(d, conn, req, nil)
			if got := decodeDispatchResponse(t, conn); got.OK || got.Error != "lead1 is "+state {
				t.Errorf("expected a local refusal, got %+v", got)
			}
		})
	}
}
