package tui

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

const copyWarning = "this window runs from the installed file; restart it right after an upgrade"

func TestWindowCopy_OneLogAndOneLineToSuper(t *testing.T) {
	for _, serve := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			logs, lines := captureLogs(t), recordInitechLines(t)
			p := testPane("super")
			report := newTestTUI(p).sendWindowCopyNotice
			if serve {
				report = (&Daemon{panes: []*Pane{p}}).sendWindowCopyNotice
			}
			report(windowCopyNotice(nil))
			synctest.Wait()
			if len(lines.all()) != 0 || strings.Contains(logs.String(), copyWarning) {
				t.Fatal("warned on success")
			}
			report(windowCopyNotice(errors.New("disk full")))
			synctest.Wait()
			if got := lines.all(); !slices.Equal(got, []string{"super|initech|[from initech] " + copyWarning}) {
				t.Fatalf("serve=%v lines=%q", serve, got)
			}
			if got := logs.String(); strings.Count(got, copyWarning) != 1 || !strings.Contains(got, "disk full") {
				t.Fatalf("serve=%v log=%q", serve, got)
			}
		})
	}
}

func TestWindowCopy_ViewerTellsWindowOnesSuper(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		mux := NewControlMux(client)
		defer mux.Close()
		p := &RemotePane{name: "super", mux: mux}
		sendViewerCopyNotice([]PaneView{testPane("other"), p}, copyWarning)
		var cmd ControlCmd
		line, err := bufio.NewReader(server).ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(line, &cmd); err != nil {
			t.Fatal(err)
		}
		if cmd.Action != "send" || cmd.Target != "super" || cmd.From != "initech" || !cmd.Enter ||
			cmd.Text != "[from initech] "+copyWarning {
			t.Fatalf("unexpected viewer send: %v", cmd.Action)
		}
		if err := json.NewEncoder(server).Encode(ControlResp{ID: cmd.ID, OK: true}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
	})
}
