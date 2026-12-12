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

type entry[T any] struct {
	Value         T
	AsOf, Next    time.Time
	Failed, Final bool
}

var errUnavailable = errors.New("repository read unavailable")

// cached serializes the whole read/check/refresh/write on a separate inode:
// replacing the answer must not release the lock. Record the attempt before
// launching gh so even an interrupted or failed read observes the cooldown.
func cached[T any](key string, now time.Time, refresh func(*entry[T]) error) (entry[T], error) {
	var e entry[T]
	root, err := os.UserCacheDir()
	if err != nil {
		return e, errUnavailable
	}
	dir := filepath.Join(root, "initech", "repo")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return e, errUnavailable
	}
	path := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(key)))))
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return e, errUnavailable
	}
	defer lock.Close()
	if err := exclusive(lock, true); err != nil {
		return e, errUnavailable
	}
	path += ".json"
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &e) != nil {
			e = entry[T]{}
		}
	} else if !os.IsNotExist(err) {
		return e, errUnavailable
	}
	if e.Final || now.Before(e.Next) {
		if e.Failed {
			return e, errUnavailable
		}
		return e, nil
	}
	e.Next = now.Add(interval)
	e.Failed = true
	if !store(path, e) {
		return e, errUnavailable
	}
	if err := refresh(&e); err != nil {
		// The failed attempt is already on disk. Save any server reset too.
		if e.Next.After(now.Add(interval)) {
			store(path, e)
		}
		return e, errUnavailable
	}
	e.Failed = false
	e.AsOf = now
	if !store(path, e) {
		return e, errUnavailable
	}
	return e, nil
}

func store(path string, v any) bool {
	f, err := os.CreateTemp(filepath.Dir(path), ".answer-*")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	return f.Close() == nil && err == nil && os.Rename(f.Name(), path) == nil
}

type runState struct {
	Done, Exists bool
}

// RunCompleted asks once per repository and run ID, even across processes.
// A completed run remains final. A failed read never turns into a missing run.
func RunCompleted(slug, id string, now time.Time, lookup func() (string, bool, error)) (done, exists bool, err error) {
	e, err := cached("run/"+slug+"/"+id, now, func(e *entry[runState]) error {
		status, found, err := lookup()
		if err != nil || (found && status == "") {
			return errUnavailable
		}
		e.Value = runState{Done: found && status == "completed", Exists: found}
		e.Final = e.Value.Done
		return nil
	})
	if e.AsOf.IsZero() {
		return false, true, errUnavailable
	}
	return e.Value.Done, e.Value.Exists, err
}
