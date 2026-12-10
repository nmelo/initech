package scaffold

import (
	"strings"
	"testing"
)

// ini-x8qm: the rig's pane key (.initech/pane-key) is a secret; the .gitignore
// the scaffold writes keeps it out of the repo, by the whole .initech/ folder
// or by name.
func TestGitignore_KeepsThePaneKeyOutOfTheRepo(t *testing.T) {
	for _, line := range strings.Split(gitignoreContent, "\n") {
		switch strings.TrimSpace(line) {
		case ".initech/", ".initech", ".initech/pane-key":
			return
		}
	}
	t.Errorf("the scaffold's .gitignore does not keep .initech/pane-key out:\n%s", gitignoreContent)
}
