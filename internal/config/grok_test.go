package config

import (
	"path/filepath"
	"testing"
)

func TestIsGrokCommand(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want bool
	}{
		{nil, false},
		{[]string{"grok"}, true},
		{[]string{filepath.Join("bin", "grok.exe"), "--continue"}, true},
		{[]string{"A_1=x=y", "grok"}, true},
		{[]string{filepath.Join("bin", "env"), "X=", "Y=a b", "grok"}, true},
		{[]string{"env", "X=/bin/grok"}, false},
		{[]string{"env", "bad-name=x", "grok"}, false},
		{[]string{"env", "X=1", "echo", "grok"}, false},
		{[]string{"my-grok-wrapper"}, false},
		{[]string{"grokker"}, false},
	} {
		if got := IsGrokCommand(tc.argv); got != tc.want {
			t.Errorf("IsGrokCommand(%q) = %v, want %v", tc.argv, got, tc.want)
		}
	}
}
