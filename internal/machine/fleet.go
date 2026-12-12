package machine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// FleetDir is the folder inside Dir where each rig's window 1 writes its
// awake count.
const FleetDir = "fleet"

// WriteEvery is how often window 1 writes its count and reads the others.
const WriteEvery = time.Minute

// StaleAfter is how old a rig's file may be and still count: a rig that quit
// or crashed stops writing, and its file drops out by itself.
const StaleAfter = 3 * time.Minute

// FleetFile is one rig's count, as window 1 writes it.
type FleetFile struct {
	Rig   string    `json:"rig"`
	PID   int       `json:"pid"`
	Time  time.Time `json:"time"`
	Awake int       `json:"awake"`
}

// fleetName is the file a rig writes: its name with anything that is not a
// letter, digit, dot, dash or underscore replaced, so a rig name can never
// leave the folder.
func fleetName(rig string) string {
	var b strings.Builder
	for _, r := range rig {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.Trim(b.String(), ".")
	if name == "" {
		name = "rig"
	}
	return name + ".json"
}

// WriteFleet writes f to dir/fleet/<rig>.json: the folder 0700, the file
// 0600, through a temporary file and a rename so a reader never sees half
// of it.
func WriteFleet(dir string, f FleetFile) error {
	return writeFleet(dir, f, false)
}

func writeFleet(dir string, f FleetFile, final bool) error {
	folder := filepath.Join(dir, FleetDir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return fmt.Errorf("fleet folder: %w", err)
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(folder, ".tmp-*")
	if err != nil {
		return fmt.Errorf("fleet file: %w", err)
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("fleet file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("fleet file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("fleet file: %w", err)
	}
	path := filepath.Join(folder, fleetName(f.Rig))
	if final {
		// A replacement writer may already have published at this path.
		if prev, ok := readFleet(path); ok && (prev.Rig != f.Rig || prev.PID != f.PID) {
			return os.Remove(name)
		}
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("fleet file: %w", err)
	}
	return nil
}

func readFleet(path string) (FleetFile, bool) {
	var f FleetFile
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &f) != nil {
		return FleetFile{}, false
	}
	return f, true
}

// ClearFleet publishes zero at shutdown. If the write fails, try to
// remove only a record that still identifies this rig and this process.
// The caller reports the failed write even if the removal succeeds.
func ClearFleet(dir, rig string, now time.Time) error {
	f := FleetFile{Rig: rig, PID: os.Getpid(), Time: now, Awake: 0}
	err := writeFleet(dir, f, true)
	if err == nil {
		return nil
	}
	// Report the count file once, without the temporary rename source.
	var rename *os.LinkError
	if errors.As(err, &rename) {
		err = rename.Err
	}
	path := filepath.Join(dir, FleetDir, fleetName(rig))
	if prev, ok := readFleet(path); ok && prev.Rig == rig && prev.PID == f.PID {
		if removeErr := os.Remove(path); removeErr != nil {
			return fmt.Errorf("%s: %w (cleanup failed: %v)", path, err, removeErr)
		}
	}
	return fmt.Errorf("%s: %w", path, err)
}

// PIDAlive reports whether pid still names a live fleet writer. A pid
// alone can belong to an exited child or have passed to another program.
// Accept the installed executable and this build's own kernel name (which
// can be truncated). Never read arguments or match a substring.
func PIDAlive(pid int) bool {
	if pid <= 0 || pid > math.MaxInt32 {
		return false
	}
	name := liveProcessName(pid)
	return name == "initech" || (name != "" && name == liveProcessName(os.Getpid()))
}

// SumOthers is the awake count of every rig but rig (every rig when rig is
// "") from files whose writer is alive and whose age is under StaleAfter. A
// missing folder sums to 0; an unreadable or malformed file is skipped. The
// caller adds its own count, which it knows without a file.
func SumOthers(dir, rig string, now time.Time, alive func(pid int) bool) int {
	folder := filepath.Join(dir, FleetDir)
	entries, err := os.ReadDir(folder)
	if err != nil {
		return 0
	}
	own := ""
	if rig != "" {
		own = fleetName(rig)
	}
	total := 0
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".json") || strings.HasPrefix(n, ".") || n == own {
			continue
		}
		f, ok := readFleet(filepath.Join(folder, n))
		if !ok || f.Awake < 0 {
			continue
		}
		age := now.Sub(f.Time)
		if age >= StaleAfter || age < -StaleAfter || f.PID <= 0 || !alive(f.PID) {
			continue
		}
		total += f.Awake
	}
	return total
}
