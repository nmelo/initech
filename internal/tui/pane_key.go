package tui

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The pane key (ini-x8qm). A process that owns panes keeps one random rig key
// in .initech (window 1's in pane-key, the serve daemon's in pane-key-serve),
// and gives each pane INITECH_PANE_KEY: an HMAC of the agent's name under that
// key, so it is the same across window restarts and differs between rigs and
// between agents. It proves the caller's pane only where the process walk
// cannot: a chain that ends at PID 1 without passing any initech process,
// such as a Claude Code session moved to its background host (identifyConnection).
//
// The rig key and every pane key are secrets: never printed, never logged,
// never on a command line, never in an error message. There is no rotation:
// a damaged file is set aside and a new key made, and sessions that kept an
// old key then need a restart.

const (
	paneKeyFileWindowOne = "pane-key"
	paneKeyFileServe     = "pane-key-serve"
	// paneKeyEnv is the pane environment variable the CLI reads and sends.
	paneKeyEnv = "INITECH_PANE_KEY"
	// PaneKeyEnv is paneKeyEnv for the CLI.
	PaneKeyEnv = paneKeyEnv
	// paneKeyBytes is the rig key's length.
	paneKeyBytes = 32
)

// errPaneKeyUnreadable is a key file that is not 64 hex digits. It names no
// part of the file: the content may be the key.
var errPaneKeyUnreadable = fmt.Errorf("%w: not %d hex digits", errStateUnparseable, 2*paneKeyBytes)

// rigPaneKey is one process's rig key.
type rigPaneKey struct {
	secret []byte
}

// paneKeyFor is agent's pane key under k, as hex.
func (k *rigPaneKey) paneKeyFor(agent string) string {
	m := hmac.New(sha256.New, k.secret)
	m.Write([]byte(agent))
	return hex.EncodeToString(m.Sum(nil))
}

// OperatorKey is the operator's key for the rig at root (ini-lzbu): an HMAC
// of the operator's name under window 1's rig key. The app service, which
// acts as the operator, sends it with a keystroke, so the operator is proved
// by a key, never by a name the request carries; no pane is ever given it.
// It reads the rig key and never makes one: "" and the error when there is
// none. The key is a secret: never printed, logged or on a command line.
func OperatorKey(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(layoutDir(root), paneKeyFileWindowOne))
	if err != nil {
		return "", fmt.Errorf("read the rig key: %w", err)
	}
	secret, err := parsePaneKey(data)
	if err != nil {
		return "", err
	}
	return (&rigPaneKey{secret: secret}).paneKeyFor(operatorSender), nil
}

// matches reports whether key is agent's pane key under k, in constant time.
func (k *rigPaneKey) matches(key, agent string) bool {
	return key != "" && hmac.Equal([]byte(key), []byte(k.paneKeyFor(agent)))
}

// The process's rig key: agentIdentityEnv gives every pane its key from it,
// and identifyConnection checks a key against it. nil (tests, a viewer, a
// process with no project) means panes get no key and no key is accepted.
var (
	processPaneKeyMu sync.Mutex
	processPaneKey   *rigPaneKey
)

func setProcessPaneKey(k *rigPaneKey) {
	processPaneKeyMu.Lock()
	processPaneKey = k
	processPaneKeyMu.Unlock()
}

func currentPaneKey() *rigPaneKey {
	processPaneKeyMu.Lock()
	defer processPaneKeyMu.Unlock()
	return processPaneKey
}

// openRigPaneKey loads the process's rig key from root's .initech/<file>,
// making one when there is none, and makes it the process's key. A file that
// is not a key is set aside (<file>.bad-<time>) with one log line and a new
// key is made. root "" keeps no key. A key that can be neither read nor made
// leaves the process with none: the walk alone then decides, as before keys.
func openRigPaneKey(root, file string) *rigPaneKey {
	if root == "" {
		return nil
	}
	k, err := loadOrCreatePaneKey(filepath.Join(layoutDir(root), file), stateNow())
	if err != nil {
		LogWarn("pane-key", "no pane key: background sessions are identified by the process walk alone", "err", err)
		return nil
	}
	setProcessPaneKey(k)
	return k
}

// loadOrCreatePaneKey reads the key at path, or writes a new one (mode 0600)
// when there is none or the file is not a key (set aside first).
func loadOrCreatePaneKey(path string, now time.Time) (*rigPaneKey, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if secret, perr := parsePaneKey(data); perr == nil {
			return &rigPaneKey{secret: secret}, nil
		}
		if _, ok := setAsideStateFileAt("pane key", path, errPaneKeyUnreadable, now); !ok {
			return nil, fmt.Errorf("the pane key file is damaged and could not be set aside")
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("read the pane key file: %w", err)
	}
	secret := make([]byte, paneKeyBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("make a pane key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("make the pane key folder: %w", err)
	}
	if err := writeFileAtomic(takeSaveTicket(path), []byte(hex.EncodeToString(secret)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("write the pane key file: %w", err)
	}
	return &rigPaneKey{secret: secret}, nil
}

// parsePaneKey is the key in a file's content: 64 hex digits, a trailing
// newline allowed.
func parsePaneKey(data []byte) ([]byte, error) {
	secret, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(secret) != paneKeyBytes {
		return nil, errPaneKeyUnreadable
	}
	return secret, nil
}
