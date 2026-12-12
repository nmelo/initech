package appserve

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWindowCopy_ExecOnceWithLiveLock(t *testing.T) {
	r := newStableRig(t)
	env := r.env()
	t.Setenv(windowLockEnv, "")
	var dst string
	wantFailure := errors.New("exec returned")
	err := runWindowCopy(env, func(path string, args, vars []string) error {
		dst = path
		if !slices.Equal(args, os.Args) || !slices.Equal(vars[:len(vars)-1], os.Environ()) {
			t.Fatal("changed the command or its environment")
		}
		for _, dir := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
			if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("copy directory %s not private: %v", dir, err)
			}
		}
		marker := strings.TrimPrefix(vars[len(vars)-1], windowLockEnv+"=")
		fd, err := strconv.Atoi(marker)
		if err != nil {
			t.Fatal("no lock handoff")
		}
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC != 0 {
			t.Fatalf("lock lost during exec: flags=%d err=%v", flags, err)
		}
		t.Setenv(windowLockEnv, marker)
		env.Executable = func() (string, error) { return path, nil }
		if err := runWindowCopy(env, func(string, []string, []string) error {
			t.Fatal("copied window tried to exec again")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		flags, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if _, leaked := os.LookupEnv(windowLockEnv); err != nil || flags&unix.FD_CLOEXEC == 0 || leaked {
			t.Fatal("lock or marker would reach an agent")
		}
		if r.signs.Load() != 1 {
			t.Fatalf("copy checked %d times, want one", r.signs.Load())
		}
		return wantFailure
	})
	if !errors.Is(err, wantFailure) || dst == "" {
		t.Fatalf("exec failure lost: %v", err)
	}
	if fd, err := lockWindow(dst, unix.LOCK_EX); err != nil {
		t.Fatalf("failed exec leaked a lock: %v", err)
	} else {
		unix.Close(fd)
	}
}

func TestWindowCopy_RefusesUnsafeDestinations(t *testing.T) {
	for _, which := range []string{"Library", "Application Support", "initech", "versions", "version", "copy", "install lock", "prune lock", "shared", "corrupt", "bad signature", "bad reuse signature", "missing source", "no home"} {
		t.Run(which, func(t *testing.T) {
			r := newStableRig(t)
			root, err := windowRoot(r.home)
			if err != nil {
				t.Fatal(err)
			}
			_, sum, err := fileSum(r.src)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(root, fmt.Sprintf("%s-%x", relVersion, sum[:6]))
			dst := filepath.Join(dir, "initech")
			link := func(name, target string) {
				t.Helper()
				if err := os.Symlink(target, name); err != nil {
					t.Fatal(err)
				}
			}
			env := r.env()
			switch which {
			case "Library", "Application Support", "initech", "versions":
				name := root
				for filepath.Base(name) != which {
					name = filepath.Dir(name)
				}
				if err := os.Rename(name, name+"-real"); err != nil {
					t.Fatal(err)
				}
				link(name, name+"-real")
			case "version":
				link(dir, t.TempDir())
			case "shared":
				if err := os.Chmod(root, 0o755); err != nil {
					t.Fatal(err)
				}
			case "prune lock":
				link(filepath.Join(root, ".copy.lock"), r.src)
			case "copy", "install lock":
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if which == "copy" {
					link(dst, r.src)
				} else {
					link(filepath.Join(dir, ".copy.lock"), r.src)
				}
			case "corrupt", "bad reuse signature":
				if err := InstallCopy(r.codesign, r.src, dst); err != nil {
					t.Fatal(err)
				}
				if which == "corrupt" {
					if err := os.WriteFile(dst, []byte("other build"), 0o755); err != nil {
						t.Fatal(err)
					}
					break
				}
				fallthrough
			case "bad signature":
				r.codesign = func(args ...string) (string, error) {
					if args[0] == "--verify" {
						return "bad signature", os.ErrInvalid
					}
					return "Identifier=example\nTeamIdentifier=example", nil
				}
			case "missing source":
				env.Executable = func() (string, error) { return "", os.ErrNotExist }
			case "no home":
				env.Home = ""
			}
			err = runWindowCopy(env, func(string, []string, []string) error {
				t.Fatal("executed an unverified copy")
				return nil
			})
			if err == nil {
				t.Fatal("fallback has no cause to report")
			}
			if which == "bad signature" && exists(dst) {
				t.Fatal("published an invalid signature")
			}
		})
	}
}

func TestWindowCopy_PrunesOnlyKnownIdleFiles(t *testing.T) {
	r := newStableRig(t)
	root, err := windowRoot(r.home)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string) string {
		t.Helper()
		p := filepath.Join(root, name, "initech")
		if err := InstallCopy(r.codesign, r.src, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	newest := put("1.10.0-abcdef456789")
	current := put("1.9.0-000000000000")
	unknown := put("1.5.0-almost")
	idle := put("1.8.1-aaaaaaaaaaaa")
	other := filepath.Join(filepath.Dir(idle), "other")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(current), filepath.Join(root, "1.0.0-bbbbbbbbbbbb")); err != nil {
		t.Fatal(err)
	}
	pruneWindowCopies(root, filepath.Dir(current))
	for _, path := range []string{newest, current, unknown, other} {
		if !exists(path) {
			t.Errorf("removed %s", path)
		}
	}
	if exists(idle) || exists(filepath.Join(filepath.Dir(idle), ".copy.lock")) {
		t.Error("idle copy still present")
	}
}

func TestWindowCopy_AcceptsOnlyPrivateRegularFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "program")
	if ok, err := windowFileExists(path); ok || err != nil {
		t.Fatalf("missing file: %v, %v", ok, err)
	}
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := windowFileExists(path); !ok || err != nil {
		t.Fatalf("regular file: %v, %v", ok, err)
	}
	refused := func(path string) {
		t.Helper()
		if ok, err := windowFileExists(path); ok || err == nil {
			t.Fatalf("accepted unsafe file %s", path)
		}
	}
	pipe := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	refused(pipe)
	if err := os.Chmod(path, 0o775); err != nil {
		t.Fatal(err)
	}
	refused(path)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	refused(path)
}
