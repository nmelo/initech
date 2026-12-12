package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/charmbracelet/x/vt"
)

// Two 1500-character pastes into agy 1.5.30, one in a single bracket and
// one in adjacent brackets. Only the latter left a readable draft.
func TestAgyLongSend(t *testing.T) {
	body := ("Reply only OK. No tools. " + strings.Repeat("harbor ", 215))[:1499] + "Z"
	for _, tc := range []struct {
		name   string
		cols   int
		want   string
		enters int32
	}{
		{"one-turn", 100, DeliveryDelivered, 1},
		{"prefix-scrolled-away", 48, DeliveryUnconfirmed, 1},
		{"foreign-fold", 100, DeliveryUnconfirmed, 0},
		{"foreign-fold", 48, DeliveryUnconfirmed, 0},
		{"draft-already-present", 100, DeliveryHeld, 0},
		{"no-enter", 100, DeliveryDelivered, 0},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.name, tc.cols), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				capture := func(s string) string {
					return agentCapture(t, fmt.Sprintf("local-agy-1530-w%d-%s", tc.cols, s))
				}
				fold := capture("fold")
				before := strings.Replace(fold, "> [Pasted text #1 1500 chars]", ">", 1)
				if tc.name == "draft-already-present" {
					before = fold
				}
				app, p, child, _ := narrowRig(t, "generic", before, tc.cols)
				child.shows = capture("long")
				if tc.cols == 100 {
					child.after = capture("turn")
				} else {
					child.after = capture("tail")
				}
				// Choose the real screen from the bytes the PTY actually got.
				render := child.screen
				child.screen = func(screen string) string {
					if screen == child.shows {
						wire, _, _ := child.stream()
						if wire == string(bracketedBody(body)) || tc.name == "foreign-fold" {
							screen = fold
						}
					}
					return render(screen)
				}
				v := v69Send(t, app, p.name, body, tc.name != "no-enter")
				synctest.Wait()
				if v.Delivery != tc.want || child.enters.Load() != tc.enters {
					t.Fatalf("got %+v with %d Enters, want %s with %d", v, child.enters.Load(), tc.want, tc.enters)
				}
				wire, _, _ := child.stream()
				want := string(bracketedBody(body[:1000])) + string(bracketedBody(body[1000:])) + strings.Repeat("\r", int(tc.enters))
				if tc.want == DeliveryHeld {
					want = ""
				}
				if wire != want {
					t.Errorf("PTY got %d bytes in %d pastes, want %d bytes", len(wire), strings.Count(wire, "\x1b[200~"), len(want))
				}
			})
		})
	}
}

// Whitespace is trimmed for matching. A draft that happens to look like a
// folded paste still cannot prove who put the folded text in the box.
func TestAgyFoldCannotProvePaddedLabel(t *testing.T) {
	for _, draft := range []string{
		"[Pasted text #1 1500 chars]",
		"[Pasted text #9 +16 lines]",
		"[Pasted text #1 1500 chars] and a literal tail",
		"literal start [Pasted text #9 +16 lines]",
	} {
		t.Run(draft, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, child := agentCaptureRig(t, "generic", agentCapture(t, "local-agy-1512-w100-idle"))
				child.shows = strings.Replace(agentCapture(t, "local-agy-1530-w100-fold"), "[Pasted text #1 1500 chars]", draft, 1)
				body := fmt.Sprintf("%1500s", draft)
				v := v69Send(t, app, p.name, body, true)
				if v.Delivery != DeliveryUnconfirmed || child.enters.Load() != 0 {
					t.Fatalf("folded draft got %+v with %d Enters", v, child.enters.Load())
				}
			})
		})
	}
}

// Even a key queued during the first 64 KiB of a write cannot land between
// the brackets. Keep the PTY blocked until the key is in the same drain.
func TestAgyPasteKeepsKeyOutside(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		r, w := memPipe(t)
		p := &Pane{name: "seat", agentType: "generic", ptmx: w, alive: true, emu: vt.NewSafeEmulator(100, 40)}
		p.cfg.Command = []string{"agy"}
		p.emu.Write([]byte(strings.ReplaceAll(agentCapture(t, "local-agy-1512-w100-idle"), "\n", "\r\n")))
		part := strings.Repeat("a", 1000)
		body := strings.Repeat(part, 65) + "end"
		done := make(chan SendVerdict, 1)
		go func() { done <- p.SendTextVerdict(body, true) }()
		// Reading just one byte leaves the first write blocked in io.Pipe.
		var first [1]byte
		if n, err := r.Read(first[:]); n != 1 || err != nil {
			t.Fatalf("first paste byte: read %d, err %v", n, err)
		}
		queued := p.writeInput([]byte("k"))
		rest := recordPipe(t, r)
		v := <-done
		synctest.Wait()
		w.Close()
		<-rest.done
		want := strings.Repeat(string(bracketedBody(part)), 65) + string(bracketedBody("end")) + "k"
		if got := string(first[:]) + rest.take(); !queued || got != want || v.Outcome != DeliveryUnconfirmed {
			t.Fatalf("queued=%t, key at %d of %d bytes (want %d), verdict without echo %+v", queued, strings.Index(got, "k"), len(got), len(want), v)
		}
	})
}

// Exact framing checks both the split positions and the byte-for-byte join.
// In particular the second paste starts with the newline before line 16.
func TestAgyPasteBoundaries(t *testing.T) {
	full := strings.Repeat("é", 1000)
	near := strings.Repeat("a", 999)
	lines := strings.Repeat("line\n", 14) + "line"
	for _, tc := range []struct {
		name  string
		parts []string
	}{
		{"1000", []string{full}},
		{"1001", []string{full, "z"}},
		{"multibyte", []string{near + "é", "終"}},
		{"combining", []string{near, "e\u0301"}},
		{"emoji", []string{near, "👩‍💻"}},
		{"15-lines", []string{lines}},
		{"16-lines", []string{lines, "\nlast"}},
		{"line-and-rune-reset", []string{lines, "\n" + near, lines, "\nlast"}},
		{"CRLF", []string{near, "\r\nend"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Join(tc.parts, "")
			var want strings.Builder
			for _, part := range tc.parts {
				want.Write(bracketedBody(part))
			}
			got := agyPasteBody(body)
			if string(got) != want.String() {
				t.Fatalf("got %d bytes in %d pastes, want %d bytes in %d pastes", len(got), strings.Count(string(got), "\x1b[200~"), want.Len(), len(tc.parts))
			}
		})
	}
}

func TestAgyPasteScope(t *testing.T) {
	long := strings.Repeat("z", 1500)
	for _, tc := range []struct {
		family, idle, body string
	}{
		{"generic", "local-agy-1511-idle", ""},
		{"generic", "local-agy-1512-w33-idle", "fix tests"},
		{"generic", "local-agy-1511-busy", long},
		{"codex", "local-codex-0170-idle", long},
	} {
		t.Run(tc.idle, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, child := agentCaptureRig(t, tc.family, agentCapture(t, tc.idle))
				child.shows = agentCapture(t, tc.idle)
				want, expected := DeliveryUnconfirmed, string(bracketedBody(tc.body))
				switch tc.body {
				case "":
					want, expected = DeliveryNotDelivered, ""
				case "fix tests":
					child.shows = agentCapture(t, "local-agy-1512-w33-draft")
					child.after = "> fix tests\n\n" + agentCapture(t, tc.idle)
					want = DeliveryDelivered
					expected += "\r"
				}
				v := v69Send(t, app, p.name, tc.body, true)
				wire, _, _ := child.stream()
				if v.Delivery != want || wire != expected {
					t.Fatalf("got %+v and %d bytes, want %s and %d", v, len(wire), want, len(expected))
				}
			})
		})
	}
}

func TestAgyPasteOversizedCluster(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, child := agentCaptureRig(t, "generic", agentCapture(t, "local-agy-1511-idle"))
		body := strings.Repeat("a", 1000) + "b" + strings.Repeat("\u0301", 1000)
		v := v69Send(t, app, p.name, body, true)
		if wire, _, _ := child.stream(); v.Delivery != DeliveryNotDelivered || !strings.Contains(v.Error, "1000") || wire != "" {
			t.Fatalf("got %+v and %d bytes, want refusal before typing", v, len(wire))
		}
	})
}
