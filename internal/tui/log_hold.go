package tui

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// logHoldMarker is shared by every rig for this user. Only absence
// authorizes rotation. Neither a broken link nor an unreadable marker does.
// The crash handler must never need the logger's lock to decide this.
func logHoldMarker() (path string, held bool) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", true
	}
	path = filepath.Join(home, ".config", "initech", "log-hold")
	// A broken parent link and, on Windows, a non-directory parent
	// can also look like "file not found". Neither proves absence.
	for _, dir := range []string{home, filepath.Join(home, ".config"), filepath.Dir(path)} {
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			_, lookupErr := os.Lstat(dir)
			return path, dir == home || !errors.Is(lookupErr, os.ErrNotExist)
		}
	}
	_, err = os.Lstat(path)
	return path, !errors.Is(err, os.ErrNotExist)
}

// The operator's note is for status only. Don't follow a link, block on a
// special file or send terminal controls from the note to the screen.
func logHoldNote(path string) string {
	const unreadable = "marker unreadable"
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return unreadable
	}
	f, err := os.Open(path)
	if err != nil {
		return unreadable
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	if !s.Scan() {
		if s.Err() != nil {
			return unreadable
		}
		return "empty marker"
	}
	return fmt.Sprintf("%q", s.Text())
}

func logSpaceSummary(free uint64, err error) string {
	if err != nil {
		return "free space unknown"
	}
	text := fmt.Sprintf("%d bytes free", free)
	if free < 1<<30 {
		text += " (LOW DISK SPACE, less than 1 GiB free)"
	}
	return text
}

// LogHoldStatus reports the active hold and this rig's retained log sizes.
// An unknown project must never report the caller's working directory.
func LogHoldStatus(root string) string {
	path, held := logHoldMarker()
	if !held {
		return ""
	}
	line := "Log hold ON · " + logHoldNote(path)
	if root == "" {
		return line + " · bytes kept and free space unknown"
	}
	dir := filepath.Join(root, ".initech")
	var total int64
	known := true
	for _, name := range []string{logFileName, logFileName + ".1", "crash.log", "crash.log.1"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			known = false
			continue
		}
		total += info.Size()
	}
	kept := "bytes kept unknown"
	if known {
		kept = fmt.Sprintf("%d bytes kept", total)
	}
	return line + " · " + kept + " · " + logSpaceSummary(logDiskFree(dir))
}
