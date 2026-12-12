package machine

import (
	"os"
	"strconv"
	"strings"
)

// Load5 is the machine's 5-minute load average.
func Load5() (float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	return parseLoad5(string(data))
}

// /proc/pid/stat starts with pid, (comm), state. The command itself
// may contain spaces and parentheses, so use the final closing paren.
func liveProcessName(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	stat := string(data)
	start, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if start < 0 || end <= start || end+2 >= len(stat) {
		return ""
	}
	switch stat[end+2] {
	case 'Z', 'X', 'x': // zombie or dead
		return ""
	}
	return stat[start+1 : end]
}

func readMeminfo() (string, error) {
	data, err := os.ReadFile("/proc/meminfo")
	return string(data), err
}

// ReclaimableKB is the memory the system can hand out now, in KB: the
// kernel's MemAvailable.
func ReclaimableKB() (int64, error) {
	out, err := readMeminfo()
	if err != nil {
		return 0, err
	}
	return parseMeminfoReclaimable(out)
}

// TotalKB is the machine's total memory in KB.
func TotalKB() (int64, error) {
	out, err := readMeminfo()
	if err != nil {
		return 0, err
	}
	return meminfoKB(out, "MemTotal")
}

// SwapUsedKB is the swap in use in KB.
func SwapUsedKB() (int64, error) {
	out, err := readMeminfo()
	if err != nil {
		return 0, err
	}
	return parseMeminfoSwapUsed(out)
}
