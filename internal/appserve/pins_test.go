package appserve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func putPins(t *testing.T, h http.Handler, auth, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("PUT", "/v1/pins", strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// The pinned list is stored on the Mac: none stored is [] (AC6
// feed-it-nothing), a PUT replaces it and GET returns it in order, the file
// is 0600, and both routes are behind the token.
func TestPins_StoredOnTheMacInOrderBehindTheToken(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	now := time.Unix(1_800_000_000, 0)
	s := New(Config{Backend: &fakeBackend{}, Digest: shaToken(), HasToken: true, Now: func() time.Time { return now }, StateDir: dir})
	h := s.Handler()
	auth := "Bearer " + testToken

	if code, body := get(t, h, "/v1/pins", auth); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("no pins stored: %d %s, want []", code, body)
	}
	list := `[{"rig":"cosrig","pane":"super","name":"cosrig","order":2},{"rig":"initech","pane":"eng9","name":"eng9 on the Rust twin","order":1}]`
	if code, body := putPins(t, h, auth, list); code != 200 {
		t.Fatalf("PUT: %d %s", code, body)
	}
	_, body := get(t, h, "/v1/pins", auth)
	var pins []Pin
	if err := json.Unmarshal([]byte(body), &pins); err != nil {
		t.Fatal(err)
	}
	if len(pins) != 2 || pins[0].Pane != "eng9" || pins[0].Name != "eng9 on the Rust twin" || pins[1].Rig != "cosrig" {
		t.Errorf("pins = %+v, want eng9 then cosrig's super", pins)
	}
	if st, err := os.Stat(filepath.Join(dir, PinsFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("pins file mode: %v %v", st, err)
	}

	// A second server over the same folder (a restart) has the same list.
	s2 := New(Config{Backend: &fakeBackend{}, Digest: shaToken(), HasToken: true, StateDir: dir})
	if _, body2 := get(t, s2.Handler(), "/v1/pins", auth); body2 != body {
		t.Errorf("after a restart: %s, want %s", body2, body)
	}

	if code, _ := putPins(t, h, auth, "[]"); code != 200 {
		t.Errorf("emptying the list: %d", code)
	}
	if _, body := get(t, h, "/v1/pins", auth); strings.TrimSpace(body) != "[]" {
		t.Errorf("after emptying: %s", body)
	}

	for _, bad := range []string{"", "  ", "a", "wrong"} {
		if code, body := putPins(t, h, bad, list); code != 401 || body != "" {
			t.Errorf("PUT with %q: %d %q, want 401 and no body", bad, code, body)
		}
	}
}

// A PUT that is not a valid list changes nothing: a pin with no pane, the
// same pane twice, a name too long, an unknown field, null, or not JSON.
func TestPins_ABadListIsRefusedAndTheStoredOneStands(t *testing.T) {
	dir := t.TempDir()
	s := New(Config{Backend: &fakeBackend{}, Digest: shaToken(), HasToken: true, StateDir: dir})
	h := s.Handler()
	auth := "Bearer " + testToken
	good := `[{"rig":"r","pane":"p","name":"n","order":0}]`
	if code, _ := putPins(t, h, auth, good); code != 200 {
		t.Fatal("good list refused")
	}
	for name, body := range map[string]string{
		"no pane":       `[{"rig":"r","pane":"","name":"n","order":0}]`,
		"twice":         `[{"rig":"r","pane":"p","name":"a","order":0},{"rig":"r","pane":"p","name":"b","order":1}]`,
		"long name":     `[{"rig":"r","pane":"p","name":"` + strings.Repeat("x", MaxPinName+1) + `","order":0}]`,
		"unknown field": `[{"rig":"r","pane":"p","name":"n","order":0,"body":"x"}]`,
		"null":          `null`,
		"not json":      `{`,
	} {
		if code, _ := putPins(t, h, auth, body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if _, body := get(t, h, "/v1/pins", auth); !strings.Contains(body, `"pane":"p"`) || strings.Count(body, `"rig"`) != 1 {
		t.Errorf("after refused PUTs the list changed: %s", body)
	}
}

// ini-d5z0: a save made from an old copy of the pins never erases what another
// device stored since.

// pinPhone is a device's requests on one service.
type pinPhone struct {
	*testing.T
	h http.Handler
}

func pinService(t *testing.T, dir string) pinPhone {
	return pinPhone{t, New(Config{Backend: &fakeBackend{}, Digest: shaToken(), HasToken: true, StateDir: dir}).Handler()}
}

// call is one request; version is its If-Match, nil for none.
func (p pinPhone) call(method, body string, version *string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/v1/pins", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	if version != nil {
		req.Header.Set("If-Match", *version)
	}
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	return rec
}

func (p pinPhone) read() (list, version string) {
	p.Helper()
	rec := p.call("GET", "", nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		p.Errorf("GET: %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	return strings.TrimSpace(rec.Body.String()), rec.Header().Get("ETag")
}

func pinList(panes ...string) string {
	pins := []Pin{}
	for i, p := range panes {
		pins = append(pins, Pin{Rig: "r", Pane: p, Order: i})
	}
	raw, _ := json.Marshal(pins)
	return string(raw)
}

const pinsMoved = `{"error":"the pins changed on another device; read them again"}`

func TestPins_ASaveFromAnOldCopyIsRefused(t *testing.T) {
	p := pinService(t, t.TempDir())
	_, first := p.read()
	if len(first) < 10 || first[0] != '"' || first[len(first)-1] != '"' {
		t.Fatalf("version %q of an empty list, want one in quotes", first)
	}
	a := p.call("PUT", pinList("a"), &first)
	second := a.Header().Get("ETag")
	if a.Code != 200 || second == first || a.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the first pin: %d, version %q after %q", a.Code, second, first)
	}
	b := p.call("PUT", pinList("b"), &first)
	if b.Code != 412 || strings.TrimSpace(b.Body.String()) != pinsMoved || b.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a save from the old copy: %d %s, want 412 %s", b.Code, b.Body, pinsMoved)
	}
	if v := b.Header().Get("ETag"); v != second {
		t.Errorf("the refusal names version %q, want the stored list's, %q", v, second)
	}
	if list, now := p.read(); list != pinList("a") || now != second {
		t.Errorf("after it: %s version %q, want a's list and %q", list, now, second)
	}
	if again := p.call("PUT", pinList("a", "b"), &second); again.Code != 200 {
		t.Errorf("read again and made again: %d", again.Code)
	}
	if list, _ := p.read(); list != pinList("a", "b") {
		t.Errorf("at the end %s, want both", list)
	}
}

// The app of today sends no version: its saves are stored and answered as
// before. A version that is wrong, empty or a star is never "no version".
func TestPins_NoVersionStoresAndAWrongOneDoesNot(t *testing.T) {
	p := pinService(t, t.TempDir())
	for _, list := range []string{pinList("a"), pinList("b"), pinList()} {
		if rec := p.call("PUT", list, nil); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != list {
			t.Errorf("no version: %d %s, want 200 and the list", rec.Code, rec.Body)
		}
	}
	_, now := p.read()
	for _, wrong := range []string{"", "*", `"0"`, strings.Trim(now, `"`), "W/" + now} {
		if rec := p.call("PUT", pinList("x"), &wrong); rec.Code != 412 {
			t.Errorf("version %q: %d, want 412", wrong, rec.Code)
		}
	}
	if list, _ := p.read(); list != "[]" {
		t.Errorf("a wrong version stored %s", list)
	}
}

// The version is the list's own: the same after a restart, for a list sent in
// another order and for none stored and an empty one; another for any change.
func TestPins_TheVersionIsTheListsOwn(t *testing.T) {
	dir := t.TempDir()
	p := pinService(t, dir)
	_, none := p.read()
	p.call("PUT", pinList(), nil)
	if _, empty := p.read(); empty != none {
		t.Errorf("an emptied list's version %q, none stored %q", empty, none)
	}
	put := p.call("PUT", `[{"rig":"r","pane":"b","name":"","order":1},{"rig":"r","pane":"a","name":"","order":0}]`, nil).Header().Get("ETag")
	if _, got := p.read(); got != put {
		t.Errorf("PUT says version %q, GET %q", put, got)
	}
	if _, got := pinService(t, dir).read(); got != put {
		t.Errorf("after a restart %q, want %q", got, put)
	}
	seen := map[string]string{put: "the list"}
	for name, list := range map[string]string{
		"a name":  `[{"rig":"r","pane":"a","name":"n","order":0},{"rig":"r","pane":"b","name":"","order":1}]`,
		"a place": `[{"rig":"r","pane":"a","name":"","order":0},{"rig":"r","pane":"b","name":"","order":2}]`,
		"a rig":   `[{"rig":"q","pane":"a","name":"","order":0},{"rig":"r","pane":"b","name":"","order":1}]`,
		"fewer":   pinList("a"),
	} {
		v := p.call("PUT", list, nil).Header().Get("ETag")
		if was := seen[v]; was != "" {
			t.Errorf("%s changed: the version of %s", name, was)
		}
		seen[v] = name
	}
}

// A list refused today is refused the same way with any version, and leaves
// the list and its version as they were.
func TestPins_ABadListIsStill400WhateverItsVersion(t *testing.T) {
	p := pinService(t, t.TempDir())
	p.call("PUT", pinList("a"), nil)
	_, now := p.read()
	old := `"old"`
	for _, body := range []string{pinList("b", "b"), `[{"rig":"r","pane":""}]`, "null", "{"} {
		for _, version := range []*string{nil, &now, &old} {
			if rec := p.call("PUT", body, version); rec.Code != 400 {
				t.Errorf("%s: %d, want 400", body, rec.Code)
			}
		}
	}
	if list, v := p.read(); list != pinList("a") || v != now {
		t.Errorf("after refused lists: %s, version %q", list, v)
	}
}

// A stored file that cannot be read is no version to compare with.
func TestPins_AnUnreadableFileIsNotOverwrittenByAVersionedSave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, PinsFile), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := pinService(t, dir)
	v := `"any"`
	if rec := p.call("PUT", pinList("a"), &v); rec.Code != 500 {
		t.Errorf("with a version: %d, want 500 as GET gives", rec.Code)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, PinsFile)); string(raw) != "{broken" {
		t.Errorf("the file is now %q", raw)
	}
}

// Two devices that save at the same moment, many times over, each reading
// again when refused as the app does: every pin is there at the end.
func TestPins_TwoDevicesAtOnceLoseNothing(t *testing.T) {
	p := pinService(t, t.TempDir())
	const rounds = 60
	var wg sync.WaitGroup
	for _, who := range []string{"phone", "pad"} {
		wg.Go(func() {
			for i := range rounds {
				for {
					rec := p.call("GET", "", nil)
					var pins []Pin
					json.Unmarshal(rec.Body.Bytes(), &pins)
					pins = append(pins, Pin{Rig: who, Pane: fmt.Sprint(i), Order: len(pins)})
					body, _ := json.Marshal(pins)
					version := rec.Header().Get("ETag")
					code := p.call("PUT", string(body), &version).Code
					if code == 200 {
						break
					}
					if code != 412 {
						t.Errorf("%s %d: %d", who, i, code)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	list, _ := p.read()
	for _, who := range []string{"phone", "pad"} {
		if n := strings.Count(list, `"rig":"`+who+`"`); n != rounds {
			t.Errorf("%s has %d pins of %d", who, n, rounds)
		}
	}
}
