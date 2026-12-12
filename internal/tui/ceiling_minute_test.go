package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Use the production reader and refresh. The first read is idle. On the
// next read, a two-second look sees only the final spike. A full minute
// sees three separate three-second spikes and 51 seconds at 60%.
func TestCeiling_BackgroundMinute(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the iostat reader runs on macOS")
	}
	for _, tc := range []struct {
		name string
		row  string
		want string
		hold bool
	}{
		{"three spikes", "30 30 40", "CPU 66% over 60 s", false},
		{"sustained", "50 43 7", "CPU 93% over 60 s", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fm := ceilingAt(t, 45)
			dir := t.TempDir()
			script := `#!/bin/sh
printf 'cpu\nus sy id\n13 12 75\n'
if [ ! -f "$0.started" ]; then
  : > "$0.started"
  printf '10 9 81\n10 9 81\n'
  exit 0
fi
if [ "$8" = 3 ]; then
  printf '50 50 0\n50 50 0\n'
  exit 0
fi
[ "$*" = "-d -C -n 0 -w 1 -c 61" ] || exit 2
i=1
while [ "$i" -le 60 ]; do
  case "$i" in 20|40|60) printf 'cpu\nus sy id\n';; esac
  case "$i" in
    5|6|7|31|32|33|58|59|60) echo "SPIKE";;
    *) echo "BASE";;
  esac
  i=$((i+1))
done
`
			spike := "50 50 0"
			if tc.hold {
				spike = tc.row
			}
			script = strings.NewReplacer("SPIKE", spike, "BASE", tc.row).Replace(script)
			if err := os.WriteFile(filepath.Join(dir, "iostat"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			reads, fake := defaultCeilingReads(), fm.reads()
			reads.dir, reads.procTable, reads.alive = fake.dir, fake.procTable, fake.alive
			reads.freeKB, reads.totalKB, reads.swapKB, reads.load5 = fake.freeKB, fake.totalKB, fake.swapKB, fake.load5
			synctest.Test(t, func(t *testing.T) {
				tu := newTestTUI()
				defer tu.requestQuit()
				tu.ceiling.reads = &reads
				now := time.Now()
				tu.stepCeiling(now)
				if f := tu.FleetSnapshot(); f.AtCeiling || !strings.Contains(f.Line, "CPU 19% over 2 s") {
					t.Fatalf("launch: %+v", f)
				}
				tu.refreshMachineCeiling(now.Add(time.Minute))
				synctest.Wait()
				f := tu.FleetSnapshot()
				ok, words := tu.ceiling.gate.Admit()
				if f.AtCeiling != tc.hold || ok == tc.hold || !strings.Contains(f.Line, tc.want) ||
					(tc.hold && !strings.Contains(words, tc.want)) {
					t.Fatalf("minute: %s, admit=%v, refusal=%q", f.Line, ok, words)
				}
			})
		})
	}
}

// Start the next sample as soon as the launch reading is taken. The command
// must be cancelled even if the window quits before its first minute tick.
func TestCeiling_MinuteStopsOnQuit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tu := newTestTUI()
		reads := ceilingAt(t, 45).reads()
		reads.cpu = func() (float64, error) { return 19, nil }
		started, stopped := make(chan struct{}), make(chan struct{})
		reads.minuteCPU = func(ctx context.Context) (float64, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return 0, ctx.Err()
		}
		tu.ceiling.reads = reads
		tu.stepCeiling(time.Now())
		synctest.Wait()
		select {
		case <-started:
		default:
			t.Fatal("launch did not start a sample for the first minute")
		}
		tu.requestQuit()
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("sample still running after quit")
		}
	})
}

func TestCeiling_MinuteErrorUsesLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tu := newTestTUI()
		defer tu.requestQuit()
		reads := ceilingAt(t, 45).reads()
		reads.cpu = func() (float64, error) { return 19, nil }
		reads.minuteCPU = func(context.Context) (float64, error) { return 19, errors.New("partial minute") }
		tu.ceiling.reads = reads
		now := time.Now()
		tu.stepCeiling(now)
		tu.refreshMachineCeiling(now.Add(time.Minute))
		synctest.Wait()
		if ok, why := tu.ceiling.gate.Admit(); ok || !strings.Contains(why, "load 45 at or over 30") || !strings.Contains(why, "CPU unreadable") {
			t.Fatalf("failed sample: %v %q", ok, why)
		}
	})
}
