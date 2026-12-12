package tui

import (
	"fmt"
	"slices"
	"time"

	"github.com/nmelo/initech/internal/schedule"
)

// claimDatedLocked consumes each due job in the same write that records who
// to warn if the process stops before it knows the outcome. A skip needs no
// receipt. An unconfirmed receipt without a live delivery is from a previous
// process. Report it, never try to reconstruct or replay the send.
func (s *rigScheduler) claimDatedLocked(now time.Time) (runs []claim, interrupted []schedule.Receipt) {
	f := s.once.file
	for _, r := range f.Unconfirmed {
		if !s.inFlight[r.ID] {
			interrupted = append(interrupted, r)
			s.inFlight[r.ID] = true
		}
	}

	next := *f
	next.Jobs = nil
	var skips []string
	for _, j := range f.Jobs {
		d := j.Decide(now, s.started)
		switch {
		case d.Skip:
			skips = append(skips, fmt.Sprintf("schedule %s (to %s): %s", j.ID, j.To, schedule.SkipResult(d.Late, d.Runs)))
		case d.Fire:
			runs = append(runs, claim{job: j, due: d.Due, missed: d.Missed, late: d.Late})
			next.Unconfirmed = append(next.Unconfirmed, schedule.Receipt{ID: j.ID, Owner: j.Owner, To: j.To})
		default:
			next.Jobs = append(next.Jobs, j)
		}
	}
	if len(skips)+len(runs) == 0 {
		return nil, interrupted
	}
	if err := schedule.SaveClaim(s.once.path, &next); err != nil {
		// Directory sync may have failed after rename. Re-read before the
		// next claim, even on a filesystem with coarse timestamps.
		s.once.revision++
		s.once.modTime = time.Time{}
		LogWarn("schedule", "could not confirm removal in schedule-once.yaml, no jobs sent", "err", err)
		return nil, interrupted
	}
	s.once.saved(&next)
	for _, c := range runs {
		s.inFlight[c.job.ID] = true
	}
	for _, line := range skips {
		LogInfo("schedule", line)
	}
	return runs, interrupted
}

// finishDatedLocked clears only this claim. A failed write leaves a warning
// for the next start, never another runnable job.
func (s *rigScheduler) finishDatedLocked(id string) {
	f := s.once.file
	f.Unconfirmed = slices.DeleteFunc(f.Unconfirmed, func(r schedule.Receipt) bool { return r.ID == id })
	if err := s.once.save(f); err != nil {
		LogWarn("schedule", "could not clear dated delivery receipt", "id", id, "err", err)
	}
}

// warnOwner waits for the ordinary send path to accept the warning, even
// when super owns the job. A refusal leaves the receipt marked in flight
// so it is reported on restart, not on every tick.
func (s *rigScheduler) warnOwner(owner, line string) bool {
	LogWarn("schedule", line)
	if ok, why := s.host.deliver(owner, "[from initech] "+line, initechSender); !ok {
		LogWarn("schedule", "could not notify dated job owner", "owner", owner, "err", why)
		return false
	}
	return true
}
