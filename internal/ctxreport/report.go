package ctxreport

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/claude"
)

// Stats retains the sum so every distinct call has equal weight.
type Stats struct {
	Calls, Compactions  int
	Total, Latest, Peak int64
	First, Last         time.Time
}

func (s *Stats) merge(other Stats) {
	s.Compactions += other.Compactions
	if other.Calls == 0 {
		return
	}
	if s.Calls == 0 || other.First.Before(s.First) {
		s.First = other.First
	}
	if s.Calls == 0 || !other.Last.Before(s.Last) {
		s.Last, s.Latest = other.Last, other.Latest
	}
	s.Calls += other.Calls
	s.Total += other.Total
	s.Peak = max(s.Peak, other.Peak)
}

// Sessions is a set of transcripts keyed by path. Two roles may share a
// workspace, and forks in different workspaces can replay the same calls.
type Sessions struct{ files map[string]*index }

// Merge includes the other transcripts once, even for overlapping roles.
func (s *Sessions) Merge(other Sessions) {
	if s.files == nil {
		s.files = make(map[string]*index)
	}
	maps.Copy(s.files, other.files)
}

// Sessions reads a local agent's sessions and subagent transcripts, including
// both spellings of a symlinked workspace. The boolean reports whether
// either folder exists, even if it has no transcripts.
func (c *Cache) Sessions(dir string) (Sessions, bool, error) {
	folders, err := sessionFolders(dir)
	if err != nil {
		return Sessions{}, false, err
	}
	found := false
	files := make(map[string]*index)
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if path == folder && d == nil && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if path == folder {
				if !d.IsDir() {
					return fmt.Errorf("expected a Claude session folder at %q", folder)
				}
				found = true
				return nil
			}
			if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			idx, err := c.session(path)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			files[path] = idx
			return nil
		})
		if err != nil {
			return Sessions{}, false, err
		}
	}
	return Sessions{files: files}, found, nil
}

// Stats counts the last usage per message across the whole selection, then
// filters to [start, end). Leave each call in its session for compaction
// detection. Sorting paths breaks timestamp ties independently of role order.
func (s Sessions) Stats(start, end time.Time) Stats {
	paths := slices.Sorted(maps.Keys(s.files))
	owner := make(map[string]*index)
	for _, path := range paths {
		idx := s.files[path]
		for id, call := range idx.Calls {
			if old := owner[id]; old == nil || call.At.After(old.Calls[id].At) {
				owner[id] = idx
			}
		}
	}
	var stats Stats
	for _, path := range paths {
		stats.merge(s.files[path].stats(start, end, owner))
	}
	return stats
}

func sessionFolders(dir string) ([]string, error) {
	root := os.Getenv("CLAUDE_CONFIG_DIR")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(home, ".claude")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	out := []string{claude.ProjectDir(root, dir)}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil {
		if folder := claude.ProjectDir(root, real); folder != out[0] {
			out = append(out, folder)
		}
	}
	return out, nil
}

func (c *Cache) session(path string) (*index, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	id, err := identity(f, info)
	if err != nil {
		return nil, err
	}
	return c.read(path, id, info.Size(), f)
}

// A few thousand tokens after a large context is evidence of compaction
// in sessions without an explicit marker. Never compare across files.
const compactFloor = 10_000

func (idx *index) stats(start, end time.Time, owner map[string]*index) Stats {
	events := make([]event, 0, len(idx.Calls)+len(idx.Boundaries))
	events = append(events, idx.Boundaries...)
	for id, call := range idx.Calls {
		if owner[id] == idx {
			events = append(events, call)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].At.Equal(events[j].At) {
			return events[i].Offset < events[j].Offset
		}
		return events[i].At.Before(events[j].At)
	})
	var s Stats
	var previous int64
	for _, e := range events {
		if !e.At.Before(end) {
			break
		}
		inWindow := !e.At.Before(start)
		if e.Boundary {
			if inWindow {
				s.Compactions++
			}
			previous = 0 // do not count the subsequent drop a second time
			continue
		}
		if inWindow {
			if previous > compactFloor && e.Tokens <= compactFloor {
				s.Compactions++
			}
			s.merge(Stats{Calls: 1, First: e.At, Last: e.At, Total: e.Tokens, Latest: e.Tokens, Peak: e.Tokens})
		}
		previous = e.Tokens
	}
	return s
}
