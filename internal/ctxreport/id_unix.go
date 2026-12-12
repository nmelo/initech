//go:build !windows

package ctxreport

import (
	"os"
	"syscall"
)

func identity(_ *os.File, info os.FileInfo) (fileID, error) {
	st := info.Sys().(*syscall.Stat_t)
	return fileID{uint64(st.Dev), uint64(st.Ino)}, nil
}
