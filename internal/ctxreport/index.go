// Package ctxreport computes per-call context statistics from Claude transcripts.
package ctxreport

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Cache remembers only the complete prefix of each transcript. Each writer
// works on a private snapshot. A concurrent older writer can cost a suffix
// rescan, but the next reader always validates the snapshot it actually got.
type Cache struct{ dir string }

type fileID struct{ Device, Inode uint64 }

type event struct {
	Boundary bool `json:",omitempty"`
	At       time.Time
	Offset   int64
	Tokens   int64
}

type index struct {
	Version    int
	ID         fileID
	Offset     int64
	Tail       string
	Calls      map[string]event
	Boundaries []event
}

const version = 1

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func (c *Cache) path(path string) string {
	return filepath.Join(c.dir, digest([]byte(path))+".idx")
}

// Open prepares the private user cache and discards indexes whose source
// transcript is gone, even for agents outside today's selection.
func Open() (*Cache, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	c := &Cache{filepath.Join(root, "initech", "ctx")}
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(c.dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected cache directory at %s", c.dir)
	}
	if info.Mode().Perm() != 0700 {
		if err := os.Chmod(c.dir, 0700); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !isIndex(entry.Name()) {
			continue
		}
		if err := c.prune(filepath.Join(c.dir, entry.Name())); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return c, nil
}

func isIndex(name string) bool {
	hash, ok := strings.CutSuffix(name, ".idx")
	return ok && len(hash) == 2*sha256.Size && strings.Trim(hash, "0123456789abcdef") == ""
}

// The first line is the quoted source path so pruning does not have to
// deserialize every agent's history. Only remove our own cache file.
func (c *Cache) prune(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && info.Mode().Perm() != 0600 {
		err = f.Chmod(0600)
	}
	if err != nil {
		f.Close()
		return err
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	f.Close()
	if err != nil && err != io.EOF {
		return err
	}
	path, err := strconv.Unquote(strings.TrimSuffix(line, "\n"))
	if err == nil && filepath.IsAbs(path) && name == c.path(path) {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(name)
}

func (c *Cache) load(path string) (*index, error) {
	data, err := os.ReadFile(c.path(path))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	header, rest, _ := bytes.Cut(data, []byte("\n"))
	sum, body, _ := bytes.Cut(rest, []byte("\n"))
	var idx index
	if string(header) != strconv.Quote(path) || string(sum) != digest(body) ||
		json.Unmarshal(body, &idx) != nil || idx.Version != version || idx.Offset < 0 || idx.Calls == nil {
		return nil, nil // disposable, including a checksum failure or older version
	}
	return &idx, nil
}

func (c *Cache) save(path string, idx *index) error {
	body, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(c.dir, ".ctx-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = fmt.Fprintf(f, "%q\n%s\n%s", path, digest(body), body); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.path(path))
}

// Check a bounded slice even on a cache hit. Truncate-and-regrow can
// preserve both the inode and the apparent length.
func tailDigest(r io.ReaderAt, offset int64) (string, error) {
	if offset == 0 {
		return digest(nil), nil
	}
	b := make([]byte, min(offset, 4096))
	if _, err := r.ReadAt(b, offset-int64(len(b))); err != nil {
		return "", err
	}
	return digest(b), nil
}

func (c *Cache) read(path string, id fileID, size int64, r io.ReaderAt) (*index, error) {
	idx, err := c.load(path)
	if err != nil {
		return nil, err
	}
	if idx != nil && idx.ID == id && idx.Offset <= size {
		tail, err := tailDigest(r, idx.Offset)
		if err != nil {
			return nil, err
		}
		if tail != idx.Tail {
			idx = nil
		} else if idx.Offset == size {
			return idx, nil
		}
	} else {
		idx = nil
	}
	if idx == nil {
		idx = &index{Version: version, ID: id, Calls: make(map[string]event)}
	}
	previous := idx.Offset
	if err := idx.scan(r, size); err != nil {
		return nil, err
	}
	// Replace a stale snapshot even when the file was truncated to zero.
	// It could later grow back to its old size with the same suffix.
	if idx.Offset != previous || idx.Tail == "" {
		idx.Tail, err = tailDigest(r, idx.Offset)
		if err != nil {
			return nil, err
		}
		if err := c.save(path, idx); err != nil {
			return nil, err
		}
	}
	return idx, nil
}
