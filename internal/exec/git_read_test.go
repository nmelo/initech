package exec

import (
	"strings"
	"testing"
)

func TestGitRead_DisablesTerminalPromptsInTheChild(t *testing.T) {
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	got, err := (&DefaultRunner{}).RunContext(t.Context(), "git", "-c", `alias.showprompt=!echo "$GIT_TERMINAL_PROMPT"`, "showprompt")
	if err != nil || strings.TrimSpace(got) != "0" {
		t.Fatalf("child prompt setting %q, %v", got, err)
	}
}
