package schedule

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOneShot_FutureLocalMinute(t *testing.T) {
	loc := time.FixedZone("test", 5*3600+1800)
	due := time.Date(2028, 2, 29, 3, 31, 0, 0, loc)
	j := Job{Owner: "eng1", To: "qa1", Message: "open", Created: due.Add(-time.Minute)}
	var f File
	for _, input := range []string{"", "2028-02-28 03:31", "2028-02-29 03:29", "2028-02-29 03:30",
		"2028-02-30 03:31", "2028-02-29 3:31", "2028-02-29 24:00", "2028-02-29 03:31 mon"} {
		j.At = input
		if id, err := f.Add(j); err == nil || id != "" || f.NextID != 0 || len(f.Jobs) != 0 {
			t.Fatalf("accepted or changed state for %q: %q %v %+v", input, id, err, f)
		}
	}
	j.At = "2028-02-29 03:31"
	if id, err := f.Add(j); id != "o1" || err != nil {
		t.Fatalf("future leap day: %q %v", id, err)
	}
	if next := j.Next(j.Created, j.Created); !next.Equal(due) {
		t.Fatalf("next %v, want %v", next, due)
	}
	for _, late := range []time.Duration{-1, 0, LateBound, LateBound + 1, 10 * 24 * time.Hour} {
		now := due.Add(late)
		d := j.Decide(now, now)
		if d.Fire != (late >= 0 && late <= LateBound) || d.Skip != (late > LateBound) {
			t.Fatalf("%v late: %+v", late, d)
		}
		if late >= 0 && (!d.Due.Equal(due) || d.Runs != 1 || d.Late != late || d.Missed != (late > 0)) {
			t.Fatalf("%v late: wrong slot %+v", late, d)
		}
		if next := j.Next(now, now); (late > LateBound && !next.IsZero()) || (late <= LateBound && !next.Equal(due)) {
			t.Fatalf("%v late, next %v", late, next)
		}
	}
	j.LastRun = &due
	if d := j.Decide(due, due); d.Fire || d.Skip {
		t.Fatalf("already claimed: %+v", d)
	}
}

func TestOneShot_OnlyDatedRowsInOwnFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedule-once.yaml")
	if f, err := Load(path); err != nil || len(f.Jobs) != 0 {
		t.Fatalf("missing file: %+v %v", f, err)
	}
	if f, err := parse(path, nil); err != nil || len(f.Jobs)+len(f.Unconfirmed) != 0 {
		t.Fatalf("empty file: %+v %v", f, err)
	}
	j := Job{Owner: "eng1", To: "qa1", ID: "o1", At: "2026-11-09 03:31", Message: "open", Created: at(4, 8, 0), Due: ptr(at(9, 3, 31))}
	for _, tc := range []struct{ file, id, when string }{
		{FileName, "s1", j.At}, {"schedule-once.yaml", "s1", j.At},
		{"schedule-once.yaml", "o1", "03:31"}, {FileName, "o1", "03:31"},
	} {
		row := j
		row.ID, row.At = tc.id, tc.when
		if row.At == "03:31" {
			row.Due = nil
		}
		name := filepath.Join(dir, tc.file)
		if err := Save(name, &File{NextID: 1, Jobs: []Job{row}}); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(name); err == nil || !strings.Contains(err.Error(), "line ") {
			t.Fatalf("misplaced row %+v: %v", tc, err)
		}
	}
}

func TestOneShot_ReceiptMustIdentifyOneDatedSend(t *testing.T) {
	const path = "schedule-once.yaml"
	const row = "  - {id: o1, owner: eng1, to: qa1}\n"
	const good = "next_id: 1\nunconfirmed:\n" + row
	for _, bad := range []string{
		strings.Replace(good, "o1", "s1", 1),
		strings.Replace(good, "o1", "o2", 1),
		strings.Replace(good, "eng1", "' '", 1),
		strings.Replace(good, "qa1", "' '", 1),
		strings.Replace(good, "owner: eng1,", "", 1),
		strings.Replace(good, ", to: qa1", "", 1),
		good + row,
		good + "jobs:\n  - {id: o1, owner: eng1, to: qa1, at: '2026-11-09 03:31', due: 2026-11-09T03:31:00Z, message: open}\n",
	} {
		if _, err := parse(path, []byte(bad)); err == nil {
			t.Fatalf("bad receipt accepted: %s", bad)
		}
	}
	if _, err := parse(FileName, []byte(good)); err == nil {
		t.Fatal("recurring schedule accepted a receipt")
	}
	if _, err := parse(path, []byte(good)); err != nil {
		t.Fatalf("good receipt: %v", err)
	}
}

func TestOneShot_LocalTimeAcrossClockChanges(t *testing.T) {
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	var f File
	j := Job{Owner: "eng1", To: "qa1", Message: "open", Created: time.Date(2026, 3, 1, 12, 0, 0, 0, loc)}
	j.At = "2026-03-29 01:30" // Skipped when clocks move forward.
	if _, err := f.Add(j); err == nil {
		t.Fatal("accepted a nonexistent minute")
	}
	j.At = "2026-10-25 01:30" // Occurs at both 00:30 UTC and 01:30 UTC.
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)
	if _, err := f.Add(j); err != nil {
		t.Fatal(err)
	}
	if next := f.Jobs[0].Next(j.Created, j.Created); !next.Equal(first) {
		t.Errorf("ambiguous minute scheduled at %v, want %v", next, first)
	}
	j.Created = first.In(loc).Add(time.Minute)
	if _, err := f.Add(j); err == nil {
		t.Fatal("accepted the second occurrence after the first elapsed")
	}
	path := filepath.Join(t.TempDir(), "schedule-once.yaml")
	if err := Save(path, &f); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || len(got.Jobs) != 1 {
		t.Fatalf("reload: %+v %v", got, err)
	}
	now := first.In(time.FixedZone("elsewhere", -5*3600))
	if d := got.Jobs[0].Decide(now, now); !d.Fire || !d.Due.Equal(first) {
		t.Fatalf("after changing time zones: %+v", d)
	}
}

func TestOneShot_ClaimSyncOrder(t *testing.T) {
	for _, failAt := range []int{1, 2, 0} {
		dir := t.TempDir()
		path := filepath.Join(dir, OnceFileName)
		f := &File{NextID: 1, Unconfirmed: []Receipt{{ID: "o1", Owner: "eng1", To: "qa1"}}}
		failure := errors.New("sync failed")
		calls := 0
		err := save(path, f, func(file *os.File) error {
			calls++
			info, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if calls == 1 {
				if _, err := os.Stat(path); !os.IsNotExist(err) || info.IsDir() || info.Size() == 0 {
					t.Fatalf("expected the complete temp file before rename: %v, %v", info, err)
				}
			} else if got, err := Load(path); file.Name() != dir || err != nil || len(got.Unconfirmed) != 1 {
				t.Fatalf("expected the directory after rename: %s, %+v, %v", file.Name(), got, err)
			}
			if calls == failAt {
				return failure
			}
			return nil
		})
		if failAt == 0 {
			if err != nil || calls != 2 {
				t.Fatalf("success: %d syncs, %v", calls, err)
			}
		} else if !errors.Is(err, failure) || calls != failAt {
			t.Fatalf("sync %d failed: %d calls, %v", failAt, calls, err)
		}
	}
}

func TestOneShot_StoredInstantAndIDs(t *testing.T) {
	const good = "next_id: 1\njobs:\n  - {id: o1, owner: eng1, to: qa1, at: '2026-11-09 03:31', due: 2026-11-09T03:31:00+03:00, message: open}\n"
	if f, err := parse(OnceFileName, []byte(good)); err != nil || f.Jobs[0].Due == nil || !f.Jobs[0].Due.Equal(time.Date(2026, 11, 9, 0, 31, 0, 0, time.UTC)) {
		t.Fatalf("valid offset: %+v %v", f, err)
	}
	for _, bad := range []string{
		strings.Replace(good, "03:31:00", "03:32:00", 1),
		strings.Replace(good, "03:31:00", "03:31:01", 1),
		strings.Replace(good, "03:31:00", "03:31:00.1", 1),
		strings.Replace(good, ", due: 2026-11-09T03:31:00+03:00", "", 1),
		strings.Replace(good, "o1", "o0", 1),
		strings.Replace(good, "o1", "oops", 1),
		strings.Replace(good, "o1", "o2", 1),
	} {
		if _, err := parse(OnceFileName, []byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
