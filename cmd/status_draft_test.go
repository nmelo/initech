package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nmelo/initech/internal/appserve"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

// The same list reply reaches both entry points. The last pane comes from
// an older window which knows about banners but has no draft field.
func TestStatusDraft(t *testing.T) {
	skipWindows(t)
	t.Cleanup(disableColor(t))
	projects, dir := ownRigFolder(t)
	writeBasicConfig(t, dir, "demo")
	t.Setenv("INITECH_SOCKET", "")
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("PATH", t.TempDir()) // use the ribbon, never the developer's bd
	t.Chdir(dir)
	resp := paneReply(windowOneNumbers())
	resp.Data = `[
	 {"name":"one","activity":"pending","alive":true,"visible":true,"banner":"none","draft":"hello"},
	 {"name":"two","activity":"idle","alive":true,"visible":true,"banner":"none","draft":""},
	 {"name":"three","activity":"running","alive":true,"visible":true,"banner":"none","draft":"  first\n\n  next 界"},
	 {"name":"old","activity":"idle","alive":true,"visible":true,"banner":"none"}]`
	serveFakeTUI(t, tui.SocketPath(dir, "demo"), resp)
	check := func(t *testing.T, agents []map[string]any) {
		t.Helper()
		byRole := l6omByRole(t, agents)
		for name, want := range map[string]any{"one": "hello", "two": "", "three": "  first\n\n  next 界", "old": nil} {
			if got, ok := byRole[name]["draft"]; !ok || got != want {
				t.Errorf("%s draft = %#v (present %t), want %#v", name, got, ok, want)
			}
		}
	}
	t.Run("CLI", func(t *testing.T) {
		previous := statusJSON
		defer func() { statusJSON = previous }()
		statusJSON = true
		var out, stderr bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		cmd.SetErr(&stderr)
		if err := runStatus(cmd, nil); err != nil || stderr.Len() != 0 {
			t.Fatalf("status --json: %v, stderr %q", err, stderr.String())
		}
		check(t, l6omObjects(t, out.String()))
	})
	t.Run("GET", func(t *testing.T) {
		b := &appBackend{dirs: []string{projects}, runner: &iexec.DefaultRunner{}}
		s := appserve.New(appserve.Config{Backend: b, Digest: sha256.Sum256([]byte("fixture")), HasToken: true})
		req := httptest.NewRequest("GET", "/v1/status", nil)
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var body struct {
			Rigs []appserve.RigStatus `json:"rigs"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK || len(body.Rigs) != 1 || body.Rigs[0].Error != "" {
			t.Fatalf("GET /v1/status: %v, %d %s", err, rec.Code, rec.Body.String())
		}
		// The service adds its own screen field to the CLI schema.
		for _, a := range body.Rigs[0].Agents {
			if screen, ok := a["screen"]; !ok || (screen != nil) != (a["state"] == "pending") {
				t.Errorf("%s: unexpected screen for %s", a["role"], a["state"])
			}
			delete(a, "screen")
		}
		check(t, body.Rigs[0].Agents)
	})
}

func TestStatusDraftTable(t *testing.T) {
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("PATH", t.TempDir())
	noStatusFleetRead(t)
	resp := paneReply(windowOneNumbers())
	resp.Data = `[{"name":"eng1","activity":"pending","alive":true,"visible":true,"draft":"hello"}]`
	got := runStatusWith(t, resp, false, false)
	const want = "\nSession: testproj (1 agents)\n\n" +
		"  Role       Alive    Bead                                   Status\n" +
		"  eng1       yes      -                                      pending input\n\n" +
		"  merges/h 4 · main ? · median ? · closed today ?\n"
	if got != want {
		t.Errorf("table = %q, want %q", got, want)
	}
}
