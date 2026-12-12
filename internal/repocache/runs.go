package repocache

import (
	"context"
	"strconv"
	"time"
)

// Run is one push workflow run on main. Conclusion is empty until it finishes.
type Run struct {
	Conclusion string
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type runState struct {
	check
	Exists bool
}

// PushRuns shares the latest hundred main push runs across window and status
// callers. A failed refresh is unknown so it cannot trigger an alarm.
func PushRuns(ctx context.Context, run Runner, slug string, now time.Time) ([]Run, error) {
	r, err := openRepo(slug, now)
	if err != nil {
		return nil, err
	}
	defer r.lock.Close()
	err = r.update(&r.List, now, func() error {
		ctx, cancel := context.WithTimeout(ctx, ReadBudget)
		defer cancel()
		status, headers, body, err := api(ctx, run, "repos/"+slug+"/actions/runs?branch=main&event=push&per_page=100", "")
		r.Reset = retryAt(headers, now, status)
		var v struct {
			Runs []Run `json:"workflow_runs"`
		}
		if err != nil || status != "200" || body.Decode(&v) != nil || v.Runs == nil {
			return errUnavailable
		}
		r.Runs = v.Runs
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.Runs, nil
}

// RunCompleted checks a pending run at most once per interval. Keep just its
// ID once completed, so a restart does not ask again. Only a 404 means absent.
func RunCompleted(ctx context.Context, run Runner, slug, id string, now time.Time) (done, exists bool, err error) {
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return false, true, errUnavailable
	}
	r, err := openRepo(slug, now)
	if err != nil {
		return false, true, err
	}
	defer r.lock.Close()
	if r.Completed[id] {
		return true, true, nil
	}
	if r.Waiting == nil {
		r.Waiting = make(map[string]*runState)
	}
	w := r.Waiting[id]
	if w == nil {
		w = &runState{Exists: true}
		r.Waiting[id] = w
	}
	err = r.update(&w.check, now, func() error {
		ctx, cancel := context.WithTimeout(ctx, ReadBudget)
		defer cancel()
		status, headers, body, err := api(ctx, run, "repos/"+slug+"/actions/runs/"+id, "")
		r.Reset = retryAt(headers, now, status)
		if status == "404" {
			w.Exists = false
			return nil
		}
		var v struct{ Status string }
		if err != nil || status != "200" || body.Decode(&v) != nil || v.Status == "" {
			return errUnavailable
		}
		if v.Status == "completed" {
			if r.Completed == nil {
				r.Completed = make(map[string]bool)
			}
			r.Completed[id] = true
			delete(r.Waiting, id)
		}
		return nil
	})
	return r.Completed[id], w.Exists, err
}
