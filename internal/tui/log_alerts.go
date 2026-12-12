package tui

import (
	"fmt"
	"io"
	"sync"
)

// A failure can happen before the first frame, or on a goroutine holding
// the logger lock. Buffer one notification per file for the host loop.
type logAlerts struct {
	stderr   io.Writer
	messages chan string
	app      sync.Once
	crash    sync.Once
}

func newLogAlerts(stderr io.Writer) *logAlerts {
	return &logAlerts{stderr: stderr, messages: make(chan string, 2)}
}

func (a *logAlerts) failed(name string) {
	once := &a.app
	line := "Log hold ON. This session is NOT being logged to initech.log. Check permissions and free space."
	if name == "crash.log" {
		once = &a.crash
		line = "Log hold ON. A crash report was NOT written to crash.log. Check permissions and free space."
	}
	once.Do(func() {
		fmt.Fprintln(a.stderr, line)
		a.messages <- line
	})
}

// slog discards Write errors. Check at the failure too, in case the hold
// was placed while this process was running.
type logWriter struct {
	file   io.Writer
	alerts *logAlerts
}

func (w logWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if err != nil || n != len(p) {
		if _, held := logHoldMarker(); held {
			w.alerts.failed(logFileName)
		}
	}
	return n, err
}

func (t *TUI) showLogFailure(line string) {
	t.logWarning = line
	t.sendInitechLine(line)
}

func (d *Daemon) showLogFailure(line string) {
	d.consoleln(line)
	if p := d.findPane(superPaneName); p != nil {
		go initechSend(p, "[from initech] "+line, sendOrigin{From: initechSender})
	}
}
