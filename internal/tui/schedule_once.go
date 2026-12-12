package tui

import (
	"fmt"
	"slices"
	"time"

	"github.com/nmelo/initech/internal/schedule"
)

// claimDatedLocked consumes each due job in the same write that records
// who to notify. A receipt without a live delivery is from a previous
// process. Report it without reconstructing or replaying the send.
func (s *rigScheduler) claimDatedLocked(now time.Time) (runs []claim, notices []schedule.Receipt) {
	f := s.once.file
	for _, r := range f.Unconfirmed {
		if !s.inFlight[r.ID] {
			notices = append(notices, r)
			s.inFlight[r.ID] = true
		}
	}

	next := *f
	next.Jobs = nil
	var skips []schedule.Receipt
	for _, j := range f.Jobs {
		d := j.Decide(now, s.started)
		switch {
		case d.Skip:
			skips = append(skips, schedule.Receipt{ID: j.ID, Owner: j.Owner, To: j.To, SkippedLate: d.Late})
		case d.Fire:
			runs = append(runs, claim{job: j, due: d.Due, missed: d.Missed, late: d.Late})
			next.Unconfirmed = append(next.Unconfirmed, schedule.Receipt{ID: j.ID, Owner: j.Owner, To: j.To})
		default:
			next.Jobs = append(next.Jobs, j)
		}
	}
	if len(skips)+len(runs) == 0 {
		return nil, notices
	}
	next.Unconfirmed = append(next.Unconfirmed, skips...)
	if !s.once.saveClaim(&next) {
		return nil, notices
	}
	for _, c := range runs {
		s.inFlight[c.job.ID] = true
	}
	for _, r := range skips {
		s.inFlight[r.ID] = true
		LogInfo("schedule", fmt.Sprintf("schedule %s (to %s): %s", r.ID, r.To, schedule.SkipResult(r.SkippedLate, 1)))
	}
	return runs, append(notices, skips...)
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
	if v := s.host.deliver(owner, "[from initech] "+line, initechSender); v.Outcome == DeliveryNotDelivered {
		LogWarn("schedule", "could not notify dated job owner", "owner", owner, "err", v.Reason)
		return false
	}
	return true
}

// warnFromReceipt avoids the target's possibly stuck box after a send. A
// skipped job never touched that box, so its owner can always be notified.
func (s *rigScheduler) warnFromReceipt(r schedule.Receipt) bool {
	owner := r.Owner
	var line string
	if r.SkippedLate > 0 {
		line = fmt.Sprintf("schedule %s to %s: not sent, %s late, allowed %s", r.ID, r.To, schedule.LateWords(r.SkippedLate), schedule.LateWords(schedule.LateBound))
	} else {
		if owner == r.To {
			owner = ""
		}
		if r.SentAt.IsZero() {
			line = fmt.Sprintf("schedule %s to %s: delivery unconfirmed after restart, the job will not run again", r.ID, r.To)
		} else {
			result := scheduleResult(SendVerdict{Outcome: DeliveryUnconfirmed, Reason: r.Reason})
			line = fmt.Sprintf("schedule %s to %s: sent at %s, %s; peek %s before sending it again", r.ID, r.To, r.SentAt.Local().Format("15:04"), result, r.To)
		}
		LogWarn("schedule", line)
	}
	if !s.host.warnSchedule(owner, line) {
		LogWarn("schedule", "could not hand off schedule warning", "id", r.ID)
		return false
	}
	return true
}

// keepWarning leaves the receipt in flight until restart. Even if updating
// it fails, the durable bare receipt still warns without replaying the job.
func (s *rigScheduler) keepWarning(r schedule.Receipt) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, prior := range s.once.file.Unconfirmed {
		if prior.ID == r.ID {
			s.once.file.Unconfirmed[i] = r
			if err := s.once.save(s.once.file); err != nil {
				LogWarn("schedule", "could not save dated warning details", "id", r.ID, "err", err)
			}
			return
		}
	}
}
