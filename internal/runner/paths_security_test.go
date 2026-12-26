package runner

import (
	"strings"
	"testing"
)

func TestRunGoList_RejectsFlagInjection(t *testing.T) {
	bad := []string{
		"-toolexec=/bin/sh",
		"-f",
		"--help",
		"-mod=readonly",
		"foo\x00bar",
		"foo\nbar",
	}
	for _, pat := range bad {
		if _, err := runGoList("", pat); err == nil {
			t.Errorf("runGoList(%q) = nil error, want error", pat)
		} else if !strings.Contains(err.Error(), "invalid package pattern") {
			t.Errorf("runGoList(%q) error = %q, want invalid package pattern", pat, err.Error())
		}
	}
}
