// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRunGoList_RejectsFlagInjection(t *testing.T) {
	tmpDir := t.TempDir()
	sentinel := filepath.Join(tmpDir, "sentinel_executed")

	// Create an executable probe script so that if -toolexec were ever
	// interpreted by `go list`, the sentinel file would be created on disk.
	probeScript := filepath.Join(tmpDir, "probe.sh")
	if runtime.GOOS != "windows" {
		script := "#!/bin/sh\ntouch \"" + sentinel + "\"\nexec \"$@\"\n"
		if err := os.WriteFile(probeScript, []byte(script), 0o700); err != nil {
			t.Fatalf("failed to write probe script: %v", err)
		}
	}

	adversarialPatterns := []struct {
		name    string
		pattern string
	}{
		{name: "toolexec with executable probe", pattern: "-toolexec=" + probeScript},
		{name: "toolexec shell command", pattern: "-toolexec=sh -c 'echo pwned'"},
		{name: "format flag", pattern: "-f={{.Dir}}"},
		{name: "erroneous flag", pattern: "-e"},
		{name: "double dash", pattern: "--"},
		{name: "double dash tags", pattern: "--tags=evil"},
		{name: "leading space before dash", pattern: "  -e"},
		{name: "leading dash .go suffix", pattern: "-toolexec=evil.go"},
		{name: "NUL byte", pattern: "./...\x00"},
		{name: "newline control char", pattern: "./...\n-e"},
		{name: "carriage return control char", pattern: "./...\r-f={{.Dir}}"},
		{name: "escape control char", pattern: "\x1b[31m./..."},
		{name: "tab control char", pattern: "\t./..."},
		{name: "empty pattern", pattern: ""},
		{name: "whitespace only", pattern: "   "},
	}

	for _, tc := range adversarialPatterns {
		t.Run("runGoList/"+tc.name, func(t *testing.T) {
			pkgs, err := runGoList("", tc.pattern)
			if err == nil {
				t.Fatalf("expected error for adversarial pattern %q, got pkgs=%v", tc.pattern, pkgs)
			}
			if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
				t.Fatalf("sentinel file %s was created for pattern %q; command injection occurred", sentinel, tc.pattern)
			}
		})

		t.Run("ResolveTargets/"+tc.name, func(t *testing.T) {
			targets, files, err := ResolveTargets([]string{tc.pattern})
			if err == nil {
				t.Fatalf("expected error for adversarial pattern %q, got targets=%v files=%v", tc.pattern, targets, files)
			}
			if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
				t.Fatalf("sentinel file %s was created for pattern %q; command injection occurred", sentinel, tc.pattern)
			}
		})
	}
}

func TestRunGoList_AllowsValidPatternsWithSeparator(t *testing.T) {
	validPatterns := []string{
		".",
		"./...",
		"github.com/danicat/selene/internal/runner",
	}

	for _, pattern := range validPatterns {
		t.Run(pattern, func(t *testing.T) {
			pkgs, err := runGoList("", pattern)
			if err != nil {
				t.Fatalf("expected valid pattern %q to succeed with '--' separator, got error: %v", pattern, err)
			}
			if len(pkgs) == 0 {
				t.Fatalf("expected at least one package for pattern %q", pattern)
			}
		})
	}
}

func TestRun_MutationDirPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permission bits are not enforced on Windows")
	}

	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "go.mod"), []byte("module example.com/permtest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}
	srcPath := filepath.Join(projectDir, "calc.go")
	if err := os.WriteFile(srcPath, []byte("package permtest\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatalf("failed to write calc.go: %v", err)
	}
	testPath := filepath.Join(projectDir, "calc_test.go")
	if err := os.WriteFile(testPath, []byte("package permtest\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0o644); err != nil {
		t.Fatalf("failed to write calc_test.go: %v", err)
	}

	parentDir := filepath.Join(t.TempDir(), "nested-mut")
	mutDir := filepath.Join(parentDir, "run-1")

	_, err := Run([]string{srcPath}, Config{
		MutationDir: mutDir,
		Mutators:    DefaultMutators(),
		Workers:     1,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	for _, dir := range []string{parentDir, mutDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("failed to stat %s: %v", dir, err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("directory %s has mode %04o, want 0700", dir, got)
		}
	}
}
