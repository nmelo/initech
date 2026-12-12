// logger.go provides structured application logging for the TUI.
// Writes to .initech/initech.log, normally rotating at 10 MiB on startup.
// Uses log/slog for leveled, structured output.
package tui

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

const (
	logFileName    = "initech.log"
	logMaxBytes    = 10 * 1024 * 1024 // 10MB before rotation.
	logBackupCount = 1                // Keep 1 rotated file (.1).
)

// appLogger is the package-level logger. Nil until InitLogger is called.
var appLogger struct {
	mu     sync.Mutex
	logger *slog.Logger
	file   *os.File
	path   string
	alerts atomic.Pointer[logAlerts] // panic reporting must not take mu
}

// InitLogger sets up the application logger writing to .initech/initech.log.
// level is the minimum severity (slog.LevelDebug for verbose, slog.LevelInfo
// for normal). Safe to call multiple times; subsequent calls replace the logger.
// Returns a cleanup function that closes the log file.
func InitLogger(projectRoot string, level slog.Level) func() {
	return initLogger(projectRoot, level, newLogAlerts(os.Stderr))
}

func initLogger(projectRoot string, level slog.Level, alerts *logAlerts) func() {
	if projectRoot == "" {
		return func() {}
	}

	dir := filepath.Join(projectRoot, ".initech")
	os.MkdirAll(dir, 0700)

	logPath := filepath.Join(dir, logFileName)
	held := rotateIfNeeded(logPath)

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	var out io.Writer = io.Discard
	if err == nil {
		out = logWriter{f, alerts}
	} else if held {
		alerts.failed(logFileName)
	}
	handler := slog.NewTextHandler(out, &slog.HandlerOptions{
		Level: level,
	})

	appLogger.mu.Lock()
	// Close previous file if replacing.
	if appLogger.file != nil {
		appLogger.file.Close()
	}
	appLogger.logger = slog.New(handler)
	appLogger.file = f
	appLogger.path = ""
	if f != nil {
		appLogger.path = logPath
	}
	appLogger.alerts.Store(alerts)
	appLogger.mu.Unlock()

	// Each start records the decision that actually governed rotation. No
	// second state file, and no operator details copied into the log.
	if held {
		LogInfo("logger", "log hold on")
	} else {
		LogInfo("logger", "log hold off")
	}

	return func() {
		appLogger.mu.Lock()
		defer appLogger.mu.Unlock()
		if !appLogger.alerts.CompareAndSwap(alerts, nil) {
			return
		}
		if appLogger.file != nil {
			appLogger.file.Close()
			appLogger.file = nil
		}
		appLogger.logger = nil
		appLogger.path = ""
	}
}

// rotateIfNeeded returns the hold decision for the startup log. Only a
// definite absence of the marker permits replacing the backup.
func rotateIfNeeded(path string) (held bool) {
	info, err := os.Stat(path)
	_, held = logHoldMarker()
	if held || err != nil || info.Size() < logMaxBytes {
		return held
	}
	backup := path + ".1"
	os.Remove(backup)
	os.Rename(path, backup)
	return false
}

// getLogger returns the current logger, or nil if not initialized.
func getLogger() *slog.Logger {
	appLogger.mu.Lock()
	defer appLogger.mu.Unlock()
	return appLogger.logger
}

// LogDebug logs at DEBUG level with a component tag.
func LogDebug(component string, msg string, args ...any) {
	if l := getLogger(); l != nil {
		l.Debug(fmt.Sprintf("[%s] %s", component, msg), args...)
	}
}

// LogInfo logs at INFO level with a component tag.
func LogInfo(component string, msg string, args ...any) {
	if l := getLogger(); l != nil {
		l.Info(fmt.Sprintf("[%s] %s", component, msg), args...)
	}
}

// LogWarn logs at WARN level with a component tag.
func LogWarn(component string, msg string, args ...any) {
	if l := getLogger(); l != nil {
		l.Warn(fmt.Sprintf("[%s] %s", component, msg), args...)
	}
}

// LogError logs at ERROR level with a component tag.
func LogError(component string, msg string, args ...any) {
	if l := getLogger(); l != nil {
		l.Error(fmt.Sprintf("[%s] %s", component, msg), args...)
	}
}
