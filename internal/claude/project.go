// Package claude locates Claude Code transcripts.
package claude

import (
	"path/filepath"
	"strings"
)

// ProjectDir returns the session folder for a working directory. Claude
// replaces each non-alphanumeric character separately, including separators.
func ProjectDir(configDir, workDir string) string {
	key := strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' {
			return r
		}
		return '-'
	}, workDir)
	return filepath.Join(configDir, "projects", key)
}
