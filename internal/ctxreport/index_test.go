package ctxreport

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func exampleCall(tokens int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-01-01T10:00:00Z","message":{"id":"private-id","content":"private-content","usage":{"input_tokens":%d}}}`+"\n", tokens)
}

func testCache(t *testing.T) *Cache {
	t.Helper()
	for _, key := range []string{"HOME", "LocalAppData", "XDG_CACHE_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	c, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A 600 MiB JSONL file without a 600 MiB allocation or disk write.
// Repeat a valid 64 KiB non-call line, then serve the growing last lines.
type transcript struct {
	line []byte
	tail string
	read int64
}

const prefixSize = 600 << 20

func (s *transcript) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for off < prefixSize && n < len(p) {
		k := copy(p[n:], s.line[off%int64(len(s.line)):])
		n += k
		off += int64(k)
	}
	if n < len(p) {
		n += copy(p[n:], s.tail[off-prefixSize:])
	}
	s.read += int64(n)
	if n != len(p) {
		return n, io.EOF
	}
	return n, nil
}

func TestIncremental(t *testing.T) {
	cache := testCache(t)
	const start = `{"type":"user","message":{"content":"`
	const end = "\"}}\n"
	line := start + strings.Repeat("x", (64<<10)-len(start)-len(end)) + end
	s := &transcript{line: []byte(line), tail: exampleCall(123)}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	next := strings.Replace(exampleCall(456), "10:00", "10:01", 1)
	for i, more := range []string{"", next[:50], next[50:], ""} {
		s.tail += more
		s.read = 0
		size := int64(prefixSize + len(s.tail))
		idx, err := cache.read(path, fileID{1, 2}, size, s)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("run %d read %d of %d bytes", i, s.read, size)
		if i == 0 && s.read < size || i > 0 && s.read > 16384 {
			t.Fatalf("run %d read %d of %d bytes", i, s.read, size)
		}
		wantTokens, minute := int64(123), 0
		if i >= 2 {
			wantTokens, minute = 456, 1
		}
		if len(idx.Calls) != 1 {
			t.Fatalf("run %d: %d calls for one ID", i, len(idx.Calls))
		}
		for _, c := range idx.Calls {
			if c.Tokens != wantTokens || c.At.Minute() != minute {
				t.Fatalf("run %d: %+v", i, c)
			}
		}
	}
}

func TestInvalidation(t *testing.T) {
	cache := testCache(t)
	padding := strings.Repeat("{}\n", 4000)
	path := filepath.Join(t.TempDir(), "session.jsonl")
	for _, tc := range []struct {
		name string
		id   fileID
		body string
		want int64
	}{
		{"initial", fileID{1, 1}, exampleCall(111) + padding, 111},
		{"device", fileID{2, 1}, exampleCall(222) + padding, 222},
		{"inode", fileID{2, 2}, exampleCall(333) + padding, 333},
		{"empty", fileID{2, 2}, "", 0},
		{"regrown with the old suffix", fileID{2, 2}, exampleCall(666) + padding, 666},
		{"truncated", fileID{2, 2}, exampleCall(444), 444},
		{"rewritten", fileID{2, 2}, exampleCall(555) + "{}\n", 555},
	} {
		idx, err := cache.read(path, tc.id, int64(len(tc.body)), strings.NewReader(tc.body))
		if err != nil || idx == nil {
			t.Fatalf("%s: %+v, %v", tc.name, idx, err)
		}
		if tc.body == "" && len(idx.Calls) == 0 {
			continue
		}
		if len(idx.Calls) != 1 {
			t.Fatalf("%s: %d calls", tc.name, len(idx.Calls))
		}
		for _, c := range idx.Calls {
			if c.Tokens != tc.want {
				t.Errorf("%s reused stale count %d", tc.name, c.Tokens)
			}
		}
	}
}

func TestDisposable(t *testing.T) {
	cache := testCache(t)
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body := []byte(exampleCall(12345))
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	idxPath := cache.path(path)
	read := func() []byte {
		t.Helper()
		if _, err := cache.read(path, fileID{1, 1}, int64(len(body)), bytes.NewReader(body)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(idxPath)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	original := read()
	if bytes.Contains(original, []byte("private-")) {
		t.Fatal("raw message text or ID in cache")
	}
	checkPrivate := func() {
		t.Helper()
		for p, perm := range map[string]os.FileMode{cache.dir: 0700, idxPath: 0600} {
			st, err := os.Stat(p)
			if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != perm {
				t.Errorf("want %o on %s: %v %v", perm, p, st, err)
			}
		}
	}
	checkPrivate()
	for _, bad := range [][]byte{
		[]byte("broken"),
		bytes.Replace(original, []byte("session.jsonl"), []byte("another.jsonl"), 1),
		bytes.Replace(original, []byte(`"Tokens":12345`), []byte(`"Tokens":98765`), 1),
	} {
		if bytes.Equal(original, bad) {
			t.Fatal("damage fixture missed its target")
		}
		if err := os.WriteFile(idxPath, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(original, read()) {
			t.Fatal("did not rebuild a damaged index")
		}
	}
	for _, invalid := range []index{
		{Version: version + 1, Calls: make(map[string]event)},
		{Version: version, Calls: make(map[string]event), Offset: -1},
		{Version: version},
	} {
		if err := cache.save(path, &invalid); err != nil {
			t.Fatal(err)
		}
		if idx, err := cache.load(path); err != nil || idx != nil {
			t.Fatalf("accepted incompatible index: %+v %v", idx, err)
		}
	}
	if err := os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, read()) {
		t.Fatal("cold index differs")
	}
	// A stale cache may be restored with broader permissions. Keep the
	// directory and the existing index private even on a warm read.
	if runtime.GOOS != "windows" {
		for p, perm := range map[string]os.FileMode{cache.dir: 0755, idxPath: 0644} {
			if err := os.Chmod(p, perm); err != nil {
				t.Fatal(err)
			}
		}
	}
	unrelated := filepath.Join(cache.dir, strings.Repeat("z", 64)+".idx")
	if err := os.WriteFile(unrelated, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Error("pruned an unrelated file", err)
	}
	checkPrivate()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(idxPath); !os.IsNotExist(err) {
		t.Errorf("orphan remains: %v", err)
	}
}

func TestConcurrent(t *testing.T) {
	cache := testCache(t)
	path := filepath.Join(t.TempDir(), "session.jsonl")
	// A reader holding the previous file must never see a writer truncate
	// or overwrite its snapshot, even if the final contents are valid.
	before := exampleCall(999)
	if _, err := cache.read(path, fileID{1, 1}, int64(len(before)), strings.NewReader(before)); err != nil {
		t.Fatal(err)
	}
	old, err := os.Open(cache.path(path))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			body := exampleCall(100 + i)
			if _, err := cache.read(path, fileID{1, 1}, int64(len(body)), strings.NewReader(body)); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	held, err := io.ReadAll(old)
	if err != nil || !bytes.Contains(held, []byte(`"Tokens":999`)) {
		t.Fatalf("previous snapshot overwritten: %v", err)
	}
	idx, err := cache.load(path)
	if err != nil || idx == nil || len(idx.Calls) != 1 {
		t.Fatalf("invalid final index: %+v %v", idx, err)
	}
	for _, c := range idx.Calls {
		if c.Tokens < 100 || c.Tokens > 107 {
			t.Errorf("mixed writes: %+v", c)
		}
	}
}

func TestReplacedTranscript(t *testing.T) {
	cache := testCache(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	replacement := filepath.Join(dir, "replacement")
	for p, tokens := range map[string]int{path: 123, replacement: 456} {
		// The same length and suffix make actual file identity decisive.
		data := exampleCall(tokens) + strings.Repeat("{}\n", 2000)
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int64) {
		t.Helper()
		idx, err := cache.session(path)
		if err != nil || len(idx.Calls) != 1 {
			t.Fatalf("session: %v %v", idx, err)
		}
		for _, call := range idx.Calls {
			if call.Tokens != want {
				t.Fatalf("read %d tokens, want %d", call.Tokens, want)
			}
		}
	}
	check(123)
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	check(456)
}
