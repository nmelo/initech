package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
)

func grokRig(t *testing.T, screen string) (*TUI, *Pane, *pkinFake) {
	t.Helper()
	app, p, child := agentCaptureRig(t, config.AgentTypeGeneric, screen)
	p.cfg.Command = []string{"env", "BEADS_DIR=../board", "grok", "--continue"}
	return app, p, child
}

func TestGrokEmptyAndUnreadable(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, child := grokRig(t, "")
		if f := p.readAgentFrame(); f.box || f.dialog || f.busy {
			t.Fatalf("empty screen read as %+v", f)
		}
		if v := v69Send(t, app, p.name, "hello", true); v.Delivery != DeliveryHeld {
			t.Errorf("empty screen got %+v, want a hold", v)
		}
		if v := keystrokePane(p, "y", sendOrigin{From: "other"}); v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeUnreadReason(p.name) {
			t.Errorf("key on a blank screen: %+v", v)
		}
		old := keystrokeScreenBudget
		keystrokeScreenBudget = 0
		defer func() { keystrokeScreenBudget = old }()
		p.renderMu.Lock()
		v := keystrokePane(p, "enter", sendOrigin{From: "super"})
		p.renderMu.Unlock()
		synctest.Wait()
		writes, _, _ := child.stream()
		if v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeUnreadReason(p.name) || writes != "" {
			t.Errorf("unreadable screen got %+v, wrote %q", v, writes)
		}
	})
}

func TestGrokToolShellIdentity(t *testing.T) {
	rig := &rigPaneKey{secret: []byte("fixture")}
	old := currentPaneKey()
	setProcessPaneKey(rig)
	t.Cleanup(func() { setProcessPaneKey(old) })
	cfg := PaneConfig{Name: "builder", AgentType: config.AgentTypeGeneric,
		Command: []string{"env", "BEADS_DIR=../board", "grok", "--continue"},
		Env:     agentIdentityEnv("builder", "/fixture.sock")}
	cmd := buildPaneCmd(cfg, 24, 100)
	key := rig.paneKeyFor(cfg.Name)
	if !slices.Contains(cmd.Env, "INITECH_AGENT="+cfg.Name) || !slices.Contains(cmd.Env, paneKeyEnv+"="+key) ||
		strings.Contains(strings.Join(cmd.Args, " "), key) {
		t.Fatal("Grok must inherit its pane identity through the environment alone")
	}

	// CLI -> tool shell -> Grok -> launcher. An unrelated pane's key
	// cannot override that walk. A detached helper needs the pane key.
	panes := []connPaneProcess{{pid: 10, identity: connIdentity{agent: cfg.Name}}, {pid: 20, identity: connIdentity{agent: "other"}}}
	for _, tc := range []struct {
		parent int
		proof  string
		end    walkEnd
	}{
		{10, rig.paneKeyFor("other"), walkPane},
		{1, key, walkOrphan},
	} {
		tree := keyChain{parent: map[int]int{13: 12, 12: 11, 11: tc.parent}}
		id, end := walkAncestry(13, panes, tree.parentOf, tree.isInitech)
		got, err := identityFrom(id, end, tc.proof, []string{"other", cfg.Name}, rig)
		if end != tc.end || err != nil || got.agent != cfg.Name {
			t.Errorf("tool shell reached %v as %q, want %v as %q (error %v)", end, got.agent, tc.end, cfg.Name, err)
		}
		if end == walkOrphan {
			if _, err := identityFrom(id, end, "", []string{cfg.Name}, rig); err == nil {
				t.Error("identified an orphaned shell without a pane key")
			}
		}
	}
}

const grokMessage = "Reply only AZURE. Use no tools."

// At 40 columns a wrapped message has a right border between the two
// parts of its text. The old Claude proof looked for one contiguous line.
func TestGrokWrappedSend(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const message = "Reply with the word IVORY only. Use no tools."
		app, p, child := grokRig(t, agentCapture(t, "local-grok-w40-landed"))
		child.shows = agentCapture(t, "local-grok-w40-wrap")
		child.after = agentCapture(t, "local-grok-w40-busy")
		v := v69Send(t, app, p.name, message, true)
		synctest.Wait()
		writes, _, _ := child.stream()
		if !v.OK || v.Delivery != DeliveryDelivered || writes != string(bracketedBody(message))+"\r" {
			t.Fatalf("wrapped send: %+v, wrote %q", v, writes)
		}
	})
}

func TestGrokSend(t *testing.T) {
	for _, tc := range []struct {
		name, echo, after, outcome string
		enters                     int32
	}{
		{"cleared", "draft", "idle", DeliveryDelivered, 1},
		{"working", "draft", "busy", DeliveryDelivered, 1},
		{"still in box", "draft", "draft", DeliveryNotDelivered, 1},
		{"still in working box", "draft", "busy draft", DeliveryNotDelivered, 1},
		{"missing echo", "idle", "idle", DeliveryNotDelivered, 0},
		{"wrong echo", "other", "idle", DeliveryNotDelivered, 0},
		{"started working before Enter", "busy draft", "idle", DeliveryNotDelivered, 0},
		{"lost box", "draft", "", DeliveryUnconfirmed, 1},
		{"changed draft", "draft", "other", DeliveryUnconfirmed, 1},
		{"dialog before submit", "trust", "idle", DeliveryNotDelivered, 0},
		{"dialog after submit", "draft", "trust", DeliveryUnconfirmed, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				screen := func(state string) string {
					switch state {
					case "":
						return ""
					case "other":
						return strings.Replace(agentCapture(t, "local-grok-w100-draft"), "AZURE", "AMBER", 1)
					case "busy draft":
						s := agentCapture(t, "local-grok-w100-busy")
						return strings.Replace(s, "│ ❯ "+strings.Repeat(" ", len(grokMessage)), "│ ❯ "+grokMessage, 1)
					default:
						return agentCapture(t, "local-grok-w100-"+state)
					}
				}
				app, p, child := grokRig(t, screen("idle"))
				child.shows, child.after = screen(tc.echo), screen(tc.after)
				v := v69Send(t, app, p.name, grokMessage, true)
				synctest.Wait()
				writes, _, _ := child.stream()
				if v.Delivery != tc.outcome || v.OK != (tc.outcome != DeliveryNotDelivered) || child.enters.Load() != tc.enters || strings.Count(writes, grokMessage) != 1 {
					t.Fatalf("got %+v, wrote %q, want %s and %d Enter", v, writes, tc.outcome, tc.enters)
				}
			})
		})
	}
}

func TestGrokHoldsUntilIdle(t *testing.T) {
	for _, state := range []string{"w100-busy", "w39-busy", "w40-trust", "w100-draft"} {
		t.Run(state, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, child := grokRig(t, agentCapture(t, "local-grok-"+state))
				v := v69Send(t, app, p.name, grokMessage, true)
				p.drainAgentQueue()
				synctest.Wait()
				writes, _, _ := child.stream()
				if !v.OK || v.Delivery != DeliveryHeld || !strings.Contains(v.Data, "receipt ") || p.QueueLen() != 1 || writes != "" {
					t.Fatalf("got %+v, queue %d, writes %q", v, p.QueueLen(), writes)
				}
				if strings.HasSuffix(state, "trust") && !strings.Contains(v.Data, "dialog (folder trust)") {
					t.Errorf("missing dialog in %q", v.Data)
				}
				if strings.HasSuffix(state, "busy") && !strings.Contains(v.Data, "queued behind a running task") {
					t.Errorf("missing busy hold in %q", v.Data)
				}
				child.shows = agentCapture(t, "local-grok-w100-draft")
				child.after = agentCapture(t, "local-grok-w100-busy")
				child.paint(agentCapture(t, "local-grok-w100-idle"))
				p.drainAgentQueue()
				synctest.Wait()
				writes, _, _ = child.stream()
				if p.QueueLen() != 0 || strings.Count(writes, grokMessage) != 1 || child.enters.Load() != 1 {
					t.Fatalf("after release: queue %d, writes %q", p.QueueLen(), writes)
				}
			})
		})
	}
}

func TestGrokSendOptions(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, child := grokRig(t, agentCapture(t, "local-grok-w40-busy"))
		v := sendAfterFixture(t, app, p, grokMessage)
		if !v.OK || v.Delivery != DeliveryHeld || !strings.Contains(v.Data, "queued behind a running task") {
			t.Fatalf("--after: %+v", v)
		}
		child.paint(agentCapture(t, "local-grok-w40-idle"))
		child.shows = agentCapture(t, "local-grok-w40-draft")
		child.after = agentCapture(t, "local-grok-w40-landed")
		p.drainAgentQueue()
		synctest.Wait()
		if p.QueueLen() != 0 || child.enters.Load() != 1 {
			t.Fatalf("release: queue %d, Enter %d", p.QueueLen(), child.enters.Load())
		}
		v = v69Send(t, app, p.name, grokMessage, false)
		synctest.Wait()
		if !v.OK || v.Delivery != DeliveryDelivered || child.enters.Load() != 1 || !p.readAgentFrame().matchesDraft(grokMessage) {
			t.Fatalf("--no-enter: %+v, Enter %d", v, child.enters.Load())
		}
	})
}

func TestGrokTrust(t *testing.T) {
	for _, size := range []string{"w100", "w39", "w40"} {
		t.Run(size, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				prompt := agentCapture(t, "local-grok-"+size+"-trust")
				// Use a fresh pane per key so the rate limit cannot mask a
				// missing trust guard on the last two names.
				for _, key := range KeystrokeKeyNames {
					_, p, child := grokRig(t, prompt)
					p.cfg.Command = []string{"grok"}
					v := keystrokePane(p, key, sendOrigin{From: "super", Urgent: true})
					if v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeAgentTrustReason {
						t.Fatalf("key %s: %+v", key, v)
					}
					synctest.Wait()
					if writes, _, _ := child.stream(); writes != "" {
						t.Fatalf("agent wrote %q", writes)
					}
				}
				_, p, child := grokRig(t, prompt)
				if v := keystrokePane(p, "y", r0q14Operator); v.Outcome != DeliveryDelivered {
					t.Errorf("operator key: %+v", v)
				}
				time.Sleep(keystrokeOperatorQuiet()) // Advance the bubble past the operator's key.
				child.paint(prompt + "\n" + agentCapture(t, "local-grok-w100-idle"))
				if v := keystrokePane(p, "n", sendOrigin{From: "other"}); v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "shows its input box") {
					t.Errorf("quoted prompt: %+v", v)
				}
				synctest.Wait()
				if writes, _, _ := child.stream(); writes != "y" {
					t.Fatalf("allowed writes %q", writes)
				}
			})
		})
	}
}

func TestGrokStatus(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, child := grokRig(t, "")
		// A Claude reply in the same directory must not fill in Grok's context.
		s484Cla(t, `{"active":"Sample"}`)
		p.sessUse = sessionUsage{model: "claude-opus-5-5", tokens: 910000, ok: true}
		for _, tc := range []struct {
			file, activity, banner, percent string
		}{
			{"local-grok-w100-idle", "idle", bannerNone, ""},
			{"local-grok-w100-busy", "running", bannerNone, "10"},
			{"local-grok-w100-landed", "idle", bannerNone, "10"},
			{"local-grok-w32-idle", "idle", bannerNone, "10"},
			{"local-grok-w24-idle", "idle", bannerNone, ""},
			{"local-grok-w40-draft", "idle", bannerNone, "0"},
			{"local-grok-w100-trust", "waiting", bannerTrust, ""},
			{"local-grok-w39-trust", "waiting", bannerTrust, ""},
		} {
			child.paint(agentCapture(t, tc.file))
			maintainPaneFrame(p)
			var last time.Time
			maintainModal([]PaneView{p}, time.Now(), &last)
			if p.attentionScreen() != (tc.banner == bannerTrust) {
				t.Errorf("%s: dialog attention = %t", tc.file, p.attentionScreen())
			}
			pct := ""
			if ctx := p.ContextFigure(); ctx != nil {
				pct = strconv.Itoa(*ctx)
			}
			if pct != tc.percent {
				t.Errorf("%s: maintenance context = %q, want %q", tc.file, pct, tc.percent)
			}
			conn := &dispatchConn{}
			dispatchIPC(app, conn, IPCRequest{Action: "list", Detail: true}, nil)
			resp := decodeDispatchResponse(t, conn)
			if !resp.OK {
				t.Fatal(resp.Error)
			}
			entry := l6omByName(t, resp.Data)[p.name]
			if string(entry["activity"]) != strconv.Quote(tc.activity) || string(entry["banner"]) != strconv.Quote(tc.banner) || string(entry["context_percent"]) != tc.percent || entry["account"] != nil {
				t.Errorf("%s: activity=%s banner=%s context=%s account present=%t", tc.file, entry["activity"], entry["banner"], entry["context_percent"], entry["account"] != nil)
			}
		}
	})
}

func TestGrokReaderSelection(t *testing.T) {
	idle := strings.Split(agentCapture(t, "local-grok-w40-idle"), "\n")
	for _, tc := range []struct {
		agentType string
		command   []string
		want      bool
	}{
		{config.AgentTypeGeneric, []string{"grok"}, true},
		{config.AgentTypeGeneric, []string{"env", "X=one", "bin/grok.exe"}, true},
		{config.AgentTypeGeneric, []string{"echo", "grok"}, false},
		{config.AgentTypeGeneric, []string{"grokker"}, false},
		{config.AgentTypeClaudeCode, []string{"grok"}, false},
		{config.AgentTypeCodex, []string{"grok"}, false},
		{config.AgentTypeOpenCode, []string{"grok"}, false},
	} {
		p := &Pane{agentType: tc.agentType, cfg: PaneConfig{Command: tc.command}}
		if p.agentReader().read(idle).free() != tc.want {
			t.Errorf("type %s command %q: want Grok box %t", tc.agentType, tc.command, tc.want)
		}
	}
}

func TestGrokFrameBoundaries(t *testing.T) {
	idle := agentCapture(t, "local-grok-w40-landed")
	p := &Pane{agentType: config.AgentTypeGeneric, cfg: PaneConfig{Command: []string{"grok.exe"}}}
	read := func(screen string) agentFrame { return p.agentReader().read(strings.Split(screen, "\n")) }
	bare := idle[strings.LastIndex(idle, "╭"):]
	bare = bare[:strings.LastIndex(bare, "╯")+len("╯")]
	if !read(bare).free() || !read("   ⠴ Waiting… 1s [stop]\nquoted\n"+bare).free() {
		t.Fatal("the idle box must stand alone and ignore earlier progress")
	}
	for _, bad := range []string{"╭", "╮", "─", "❯", "│ ❯", "│\n", "╰", "╯"} {
		if read(strings.Replace(bare, bad, " ", 1)).box {
			t.Errorf("accepted box without %q", bad)
		}
	}
	if read(bare + "\nmore\ntext").box {
		t.Error("accepted a box quoted in the transcript")
	}
	if !read(bare+"\nCtrl+c:cancel").busy || !read("Waiting… [stop]\n\n"+bare).busy {
		t.Error("ignored a busy marker next to the box")
	}
	for _, fragment := range []string{"╭──╮\n╰──╯", "│ ❯     │\n╰───────╯"} {
		if read(fragment).box {
			t.Errorf("accepted an incomplete frame %q", fragment)
		}
	}
	wrap := read(agentCapture(t, "local-grok-w40-wrap"))
	if !wrap.matchesDraft("Reply with the word IVORY only. Use no tools.") || wrap.matchesDraft("Reply with the word IVORY only.") {
		t.Errorf("lost part of wrapped draft: %q", wrap.draft)
	}
	for _, crop := range []string{"Do you trust the contents of this directory?", "Do you trust", "Yes, proceed   y\nNo, quit    n", bare + "\nDo you trust the contents of this direc"} {
		if f := read(crop); !f.dialog || f.dialogName != agentFolderTrust {
			t.Errorf("missed trust crop %q", crop)
		}
	}
	if f := read("Do you trust the contents of this project?"); f.dialog {
		t.Error("misread a different question as Grok trust")
	}
	for _, file := range []string{"local-agy-1511-idle", "local-codex-0170-idle"} {
		if read(agentCapture(t, file)).box {
			t.Errorf("read %s as Grok", file)
		}
	}
	if f := read(strings.Replace(agentCapture(t, "local-grok-w40-wrap"), "│   Use", "    Use", 1)); f.box {
		t.Error("accepted a broken wrap")
	}
}

func TestGrokEmptyStatus(t *testing.T) {
	if pct, banner := grokStatus(nil, false); pct != nil || banner != bannerNone {
		t.Errorf("empty screen: context %v, banner %q", pct, banner)
	}
	if pct, banner := grokStatus(nil, true); pct != nil || banner != bannerUnknown {
		t.Errorf("unreadable latched dialog: context %v, banner %q", pct, banner)
	}
}

func TestGrokContext(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, p, child := grokRig(t, "")
		base := agentCapture(t, "local-grok-w100-landed")
		for ratio, want := range map[string]int{
			"29k / 256k": 11, "1.3k / 256k": 0, "26k / 26k": 100,
			"25.6k / 256k": 10, "1k / 3k": 33, "0k / 256k": 0,
			"27k / 26k": -1, "26k / 0k": -1, "26k / 25…": -1, "-26k / 256k": -1, "": -1,
			"26k / 256": -1, "26k / 256k…": -1, "26k / 256k extra": -1,
		} {
			s := strings.Replace(base, "26k / 256k", ratio, 1)
			child.paint(strings.Replace(s, "AZURE", "AZURE 99k / 100k │ [Dashboard]\n", 1))
			info := PaneInfo{Alive: true}
			fillPaneDetail(&info, p)
			got := -1
			if info.ContextPercent != nil {
				got = *info.ContextPercent
			}
			if got != want {
				t.Errorf("ratio %q: got %d want %d (-1 for absent)", ratio, got, want)
			}
		}
	})
}
