package appserve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// The name is also the cleanup allowlist. Leave every unfamiliar entry alone.
var windowDirName = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)-[0-9a-f]{12}$`)

const windowLockEnv = "_INITECH_WINDOW_LOCK_FD"

// RunWindowCopy continues a release window in its own verified executable.
// An error leaves the original program running so it can warn the rig.
func RunWindowCopy(version string) error {
	if !releaseVersion.MatchString(strings.TrimPrefix(version, "v")) {
		return nil
	}
	return runWindowCopy(SystemRefreshEnv(version), syscall.Exec)
}

func runWindowCopy(env RefreshEnv, exec func(string, []string, []string) error) error {
	inherited := os.Getenv(windowLockEnv)
	os.Unsetenv(windowLockEnv)
	src, err := env.Executable()
	if err != nil {
		return err
	}
	src, err = env.Resolve(src)
	if err != nil {
		return err
	}
	// Consume the handoff before any filesystem failure can take us into
	// normal startup. An environment value alone never identifies a copy.
	fd := inheritedWindowLock(src, inherited)
	root, err := windowRoot(env.Home)
	if err != nil {
		return err
	}
	// Only the actual executable path decides this, never an environment
	// variable. A direct start of the kept program needs a lock too.
	dir := filepath.Dir(src)
	if filepath.Dir(dir) == root && windowDirName.MatchString(filepath.Base(dir)) && filepath.Base(src) == "initech" {
		if fd >= 0 {
			return unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB)
		}
		_, err := lockWindow(src, unix.LOCK_SH)
		return err
	}
	_, hash, err := fileSum(src)
	if err != nil {
		return err
	}
	dir = filepath.Join(root, fmt.Sprintf("%s-%x", env.Version, hash[:6]))
	dst := filepath.Join(dir, "initech")
	fd, err = prepareWindowCopy(env.Codesign, src, dst)
	if err != nil {
		return err
	}
	defer unix.Close(fd) // only on failure: a successful exec never returns

	// Keep the shared lock even in the gap between exec and the new Go
	// runtime starting. The copy restores close-on-exec before starting agents.
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
		return err
	}
	return exec(dst, os.Args, append(os.Environ(), windowLockEnv+"="+strconv.Itoa(fd)))
}

// windowRoot never descends through a link. The shared Application Support
// parents may be searchable, but only the owner may write them.
func windowRoot(home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", errors.New("no absolute home directory")
	}
	if fi, err := os.Lstat(home); err != nil || !fi.IsDir() {
		return "", errors.New("window home is missing or a link")
	}
	dir := home
	for _, name := range []string{"Library", "Application Support", "initech", "versions"} {
		dir = filepath.Join(dir, name)
		if err := ensureWindowDir(dir, name == "versions"); err != nil {
			return "", err
		}
	}
	return filepath.EvalSymlinks(dir)
}

func ensureWindowDir(dir string, private bool) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return checkWindowDir(dir, private)
}

func checkWindowDir(dir string, private bool) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) ||
		fi.Mode().Perm()&0o022 != 0 || (private && fi.Mode().Perm() != 0o700) {
		return fmt.Errorf("unsafe window directory %s", dir)
	}
	return nil
}

// A pre-existing link (including a dangling one), device or foreign file
// cannot stand in for a copy or either of the installer's lock files.
func windowFileExists(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) ||
		fi.Sys().(*syscall.Stat_t).Nlink != 1 || fi.Mode().Perm()&0o022 != 0 {
		return false, fmt.Errorf("unsafe window file %s", path)
	}
	return true, nil
}

// Serialize lookup, installation and pruning. InstallCopy itself replaces its
// destination, so two concurrent first starts must not both see a miss.
func prepareWindowCopy(sign Codesign, src, dst string) (int, error) {
	dir := filepath.Dir(dst)
	root := filepath.Dir(dir)
	if _, err := windowFileExists(filepath.Join(root, ".copy.lock")); err != nil {
		return -1, err
	}
	unlock, err := lockCopyDir(root, copyLockWait)
	if err != nil {
		return -1, err
	}
	defer unlock()
	if err := ensureWindowDir(dir, true); err != nil {
		return -1, err
	}
	if _, err := windowFileExists(filepath.Join(dir, ".copy.lock")); err != nil {
		return -1, err
	}
	exists, err := windowFileExists(dst)
	if err != nil {
		return -1, err
	}
	if exists {
		err = VerifyCopy(sign, src, dst)
	} else {
		err = InstallCopy(sign, src, dst)
	}
	if err != nil {
		return -1, err
	}
	fd, err := lockWindow(dst, unix.LOCK_SH)
	if err != nil {
		return -1, err
	}
	pruneWindowCopies(root, dir)
	return fd, nil
}

// A raw descriptor has no Go finalizer. Its lock lasts until process exit,
// including an abrupt exit. Children never extend that lifetime.
func lockWindow(path string, how int) (int, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Flock(fd, how|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// Never change an unrelated descriptor named by the environment.
func inheritedWindowLock(src, inherited string) int {
	var held, running unix.Stat_t
	if fd, err := strconv.Atoi(inherited); err == nil && fd >= 3 &&
		unix.Fstat(fd, &held) == nil && unix.Lstat(src, &running) == nil &&
		held.Dev == running.Dev && held.Ino == running.Ino {
		unix.CloseOnExec(fd)
		return fd
	}
	return -1
}

// Keep the highest numeric release even when starting an older version.
// Builds tied for that release stay until there is a newer release.
func pruneWindowCopies(root, current string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var newest [3]uint64
	copies := make(map[string][3]uint64)
	for _, e := range entries {
		m := windowDirName.FindStringSubmatch(e.Name())
		if !e.IsDir() || m == nil {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if checkWindowDir(dir, true) != nil {
			continue
		}
		if ok, err := windowFileExists(filepath.Join(dir, "initech")); !ok || err != nil {
			continue
		}
		var v [3]uint64
		for i := range v {
			v[i], err = strconv.ParseUint(m[i+1], 10, 64)
			if err != nil {
				return // cannot establish the newest
			}
		}
		copies[dir] = v
		if slices.Compare(v[:], newest[:]) > 0 {
			newest = v
		}
	}
	for dir, v := range copies {
		if dir == current || v == newest {
			continue
		}
		removeIdleWindow(dir)
	}
}

func removeIdleWindow(dir string) {
	path := filepath.Join(dir, "initech")
	lock := filepath.Join(dir, ".copy.lock")
	if _, err := windowFileExists(lock); err != nil {
		return
	}
	fd, err := lockWindow(path, unix.LOCK_EX)
	if err != nil {
		return // a live window, or we could not prove it idle
	}
	defer unix.Close(fd)
	if unix.Unlink(path) == nil {
		unix.Unlink(lock)
		unix.Rmdir(dir) // only an empty directory
	}
}
