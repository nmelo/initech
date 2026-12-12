// Package repocache shares reads of main and CI between windows, reports and
// the app service. Its files are disposable and contain only report data.
package repocache

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	interval = 180 * time.Second
	// ReadBudget bounds a remote read, including all pages of a commit list.
	ReadBudget = 10 * time.Second
)

// Runner executes one bounded git or gh command.
type Runner func(context.Context, string, ...string) ([]byte, error)

type check struct {
	AsOf, Next time.Time
	Failed     bool
}

// Each question has its own cooldown. The server's reset applies across
// questions. Keep the original commit fields at the top level so an existing
// answer is usable on upgrade. One file and one lock serve all run IDs.
type repository struct {
	check
	Value     History
	List      check
	Runs      []Run
	Waiting   map[string]*runState
	Completed map[string]bool
	Reset     time.Time

	path string
	lock *os.File
}

var errUnavailable = errors.New("repository read unavailable")

// Lock a separate inode so replacing the answer never releases the lock.
func openRepo(slug string, now time.Time) (*repository, error) {
	if !slugPattern.MatchString(slug) {
		return nil, errUnavailable
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return nil, errUnavailable
	}
	dir := filepath.Join(root, "initech", "repo")
	if os.MkdirAll(dir, 0700) != nil {
		return nil, errUnavailable
	}
	path := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte("commits/"+strings.ToLower(slug)))))
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errUnavailable
	}
	if err := exclusive(lock, true); err != nil {
		lock.Close()
		return nil, errUnavailable
	}
	var r repository
	path += ".json"
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &r) != nil {
			r = repository{}
		}
	} else if !os.IsNotExist(err) {
		lock.Close()
		return nil, errUnavailable
	}
	r.path, r.lock = path, lock
	for id, w := range r.Waiting {
		if w == nil || !now.Before(w.Next) {
			delete(r.Waiting, id)
		}
	}
	return &r, nil
}

// Persist the attempt before asking. A crash or failed read must respect
// the same interval as a success, including a longer server-supplied reset.
func (r *repository) update(c *check, now time.Time, refresh func() error) error {
	if now.Before(c.Next) {
		if c.Failed {
			return errUnavailable
		}
		return nil
	}
	if now.Before(r.Reset) {
		return errUnavailable
	}
	c.Next, c.Failed = now.Add(interval), true
	if !r.store() {
		return errUnavailable
	}
	err := refresh()
	if err == nil {
		c.Failed = false
		c.AsOf = now
	}
	if !r.store() || err != nil {
		return errUnavailable
	}
	return nil
}

func (r *repository) store() bool {
	f, err := os.CreateTemp(filepath.Dir(r.path), ".answer-*")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	return f.Close() == nil && err == nil && os.Rename(f.Name(), r.path) == nil
}
