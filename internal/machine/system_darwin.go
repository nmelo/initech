package machine

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"

	iexec "github.com/nmelo/initech/internal/exec"
	"golang.org/x/sys/unix"
)

// CPU averages the busy percentage of all CPUs over two one-second intervals.
// Bound the read even at boot, before the first agent starts.
func CPU() (float64, error) {
	return cpuOver(context.Background(), cpuWindowSeconds)
}

// MinuteCPU averages 60 consecutive whole-machine intervals between refreshes.
func MinuteCPU(ctx context.Context) (float64, error) {
	return cpuOver(ctx, cpuMinuteSeconds)
}

func cpuOver(parent context.Context, seconds int) (float64, error) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(seconds+3)*time.Second)
	defer cancel()
	out, err := (&iexec.DefaultRunner{}).RunContext(ctx, "iostat", "-d", "-C", "-n", "0", "-w", "1", "-c", strconv.Itoa(1+seconds))
	if err != nil {
		return 0, err
	}
	return parseCPUWindow(out, seconds)
}

// Load5 is the machine's 5-minute load average.
func Load5() (float64, error) {
	out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
	if err != nil {
		return 0, err
	}
	return parseLoad5(string(out))
}

// Read state and command from the same kernel record. Signal 0 succeeds
// even for an exited process waiting for its parent to reap it.
func liveProcessName(pid int) string {
	const zombie = 5 // SZOMB in sys/proc.h
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info.Proc.P_stat == zombie {
		return ""
	}
	return unix.ByteSliceToString(info.Proc.P_comm[:])
}

// ReclaimableKB is the memory the system can hand out now, in KB: free,
// inactive and speculative pages.
func ReclaimableKB() (int64, error) {
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return 0, err
	}
	return parseVMStat(string(out))
}

// TotalKB is the machine's total memory in KB.
func TotalKB() (int64, error) {
	out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, err
	}
	return n / 1024, nil
}

// SwapUsedKB is the swap in use in KB.
func SwapUsedKB() (int64, error) {
	out, err := exec.Command("sysctl", "-n", "vm.swapusage").Output()
	if err != nil {
		return 0, err
	}
	return parseSwapUsage(string(out))
}
