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

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/danicat/selene/internal/runner"
)

func setupCLITestProject(t *testing.T) (dir, srcPath string) {
	t.Helper()
	dir = t.TempDir()

	goMod := `module example.com/clitest
go 1.20
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatalf("failed to write go.mod: %v", err)
	}

	src := `package clitest

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
`
	srcPath = filepath.Join(dir, "max.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatalf("failed to write max.go: %v", err)
	}

	testSrc := `package clitest

import "testing"

func TestMax(t *testing.T) {
	if Max(10, 5) != 10 {
		t.Fail()
	}
	if Max(3, 7) != 7 {
		t.Fail()
	}
}

func TestUnused(t *testing.T) {
	// does not assert
}
`
	testPath := filepath.Join(dir, "max_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatalf("failed to write max_test.go: %v", err)
	}

	return dir, srcPath
}

func TestCLI_EndToEnd_HumanReport(t *testing.T) {
	dir, srcPath := setupCLITestProject(t)

	config := runner.Config{
		Verbose:     false,
		MutationDir: filepath.Join(dir, "mut"),
		Mutators:    runner.DefaultMutators(),
		Workers:     2,
		Timeout:     5 * time.Second,
	}

	report, err := runner.Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}

	targets, _, err := runner.ResolveTargets([]string{srcPath})
	if err != nil {
		t.Fatalf("ResolveTargets failed: %v", err)
	}

	var discoveredTests []string
	for _, target := range targets {
		lines, err := runner.DiscoverTests(target.Dir)
		if err == nil {
			discoveredTests = append(discoveredTests, lines...)
		}
	}

	stats := runner.CalculateTestStats(discoveredTests, report.TestKills)

	var buf bytes.Buffer
	runner.PrintHumanReport(&buf, report, stats, false)
	out := buf.String()

	if !strings.Contains(out, "Total mutations:") {
		t.Errorf("expected human report to contain 'Total mutations:', got:\n%s", out)
	}
	if !strings.Contains(out, "Mutation Score:") {
		t.Errorf("expected human report to contain 'Mutation Score:', got:\n%s", out)
	}
	if !strings.Contains(out, "Test Quality Score:") {
		t.Errorf("expected human report to contain 'Test Quality Score:', got:\n%s", out)
	}
	if !strings.Contains(out, "- TestUnused") {
		t.Errorf("expected Bad test '- TestUnused' in report:\n%s", out)
	}
}

func TestCLI_EndToEnd_JSONReport(t *testing.T) {
	dir, srcPath := setupCLITestProject(t)

	config := runner.Config{
		Verbose:     true,
		MutationDir: filepath.Join(dir, "mut"),
		Mutators:    runner.DefaultMutators(),
		Workers:     2,
		Timeout:     5 * time.Second,
	}

	report, err := runner.Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("runner.Run failed: %v", err)
	}

	targets, _, err := runner.ResolveTargets([]string{srcPath})
	if err != nil {
		t.Fatalf("ResolveTargets failed: %v", err)
	}

	var discoveredTests []string
	for _, target := range targets {
		lines, err := runner.DiscoverTests(target.Dir)
		if err == nil {
			discoveredTests = append(discoveredTests, lines...)
		}
	}

	stats := runner.CalculateTestStats(discoveredTests, report.TestKills)

	data, err := runner.FormatJSONReport(report, stats, true)
	if err != nil {
		t.Fatalf("FormatJSONReport failed: %v", err)
	}

	var parsed runner.JSONReport
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("json.Unmarshal failed: %v\nJSON:\n%s", err, string(data))
	}

	if parsed.TotalMutations == 0 {
		t.Errorf("expected non-zero total mutations in JSON report")
	}
	if parsed.TestKills == nil {
		t.Errorf("expected test_kills in verbose JSON report")
	}
	if len(parsed.ZeroKillTests) != 1 || parsed.ZeroKillTests[0] != "TestUnused" {
		t.Errorf("expected ZeroKillTests [TestUnused], got %v", parsed.ZeroKillTests)
	}
}

func TestCLI_EndToEnd_ZeroMutations_Human(t *testing.T) {
	emptyReport := &runner.Report{}
	emptyStats := runner.CalculateTestStats([]string{"TestA", "TestB"}, nil)

	var buf bytes.Buffer
	runner.PrintHumanReport(&buf, emptyReport, emptyStats, false)
	out := buf.String()

	if !strings.Contains(out, "Total mutations: 0") {
		t.Errorf("expected 'Total mutations: 0', got:\n%s", out)
	}
	if !strings.Contains(out, "Mutation Score:     0.00%") {
		t.Errorf("expected 'Mutation Score:     0.00%%%%', got:\n%s", out)
	}
	if !strings.Contains(out, "Zero-kill tests (caught 0 mutations):") {
		t.Errorf("expected Zero-kill tests section, got:\n%s", out)
	}
}

func TestCLI_EndToEnd_ZeroMutations_JSON(t *testing.T) {
	emptyReport := &runner.Report{}
	emptyStats := runner.CalculateTestStats(nil, nil)

	data, err := runner.FormatJSONReport(emptyReport, emptyStats, false)
	if err != nil {
		t.Fatalf("FormatJSONReport failed: %v", err)
	}

	var parsed runner.JSONReport
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}

	if parsed.TotalMutations != 0 {
		t.Errorf("expected TotalMutations 0, got %d", parsed.TotalMutations)
	}
	if parsed.MutationScore != 0.0 {
		t.Errorf("expected MutationScore 0, got %f", parsed.MutationScore)
	}
	if parsed.GoodTests == nil || parsed.ZeroKillTests == nil {
		t.Errorf("expected non-nil empty slices in JSON, got %+v", parsed)
	}
}

func TestCLI_EndToEnd_ZeroKillTestsClassification(t *testing.T) {
	report := &runner.Report{
		Total:    4,
		Killed:   2,
		Survived: 2,
		TestKills: map[string][]string{
			"TestEffective": {"mut1", "mut2"},
		},
	}
	discoveredTests := []string{"TestEffective", "TestIneffective"}
	stats := runner.CalculateTestStats(discoveredTests, report.TestKills)

	if len(stats.GoodTests) != 1 || stats.GoodTests[0] != "TestEffective" {
		t.Errorf("expected GoodTests [TestEffective], got %v", stats.GoodTests)
	}
	if len(stats.ZeroKillTests) != 1 || stats.ZeroKillTests[0] != "TestIneffective" {
		t.Errorf("expected ZeroKillTests [TestIneffective], got %v", stats.ZeroKillTests)
	}
	if stats.TestQualityScore != 50.0 {
		t.Errorf("expected TestQualityScore 50.0, got %f", stats.TestQualityScore)
	}

	var buf bytes.Buffer
	runner.PrintHumanReport(&buf, report, stats, false)
	out := buf.String()

	if !strings.Contains(out, "Zero-kill tests (caught 0 mutations):") {
		t.Errorf("expected Zero-kill tests section in output: %s", out)
	}
	if !strings.Contains(out, "- TestIneffective") {
		t.Errorf("expected '- TestIneffective' in output: %s", out)
	}
}

func TestCLI_Version(t *testing.T) {
	if version == "" {
		t.Errorf("expected default version string to be non-empty")
	}
}

func TestCLI_EndToEnd_TimeboxFlag(t *testing.T) {
	d, err := time.ParseDuration("5m")
	if err != nil || d != 5*time.Minute {
		t.Fatalf("expected 5m, got %v (err: %v)", d, err)
	}

	d, err = time.ParseDuration("30s")
	if err != nil || d != 30*time.Second {
		t.Fatalf("expected 30s, got %v (err: %v)", d, err)
	}

	_, err = time.ParseDuration("invalid")
	if err == nil {
		t.Fatalf("expected error for invalid duration, got nil")
	}
}

func TestEnsureMutationDir_Permissions(t *testing.T) {
	t.Run("explicit nested path uses 0700", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "custom-parent")
		target := filepath.Join(parent, "mutations")

		dir, cleanup, err := ensureMutationDir(target)
		if err != nil {
			t.Fatalf("ensureMutationDir(%q) failed: %v", target, err)
		}
		defer cleanup()

		if dir != target {
			t.Fatalf("got dir %q, want %q", dir, target)
		}
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permission bits are not enforced on Windows")
		}
		for _, p := range []string{parent, target} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("failed to stat %s: %v", p, err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Errorf("directory %s mode = %04o, want 0700", p, got)
			}
		}
	})

	t.Run("GOMUTATION env uses 0700", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "env-mutations")
		t.Setenv(GOMUTATION, target)

		dir, cleanup, err := ensureMutationDir("")
		if err != nil {
			t.Fatalf("ensureMutationDir(\"\") with GOMUTATION failed: %v", err)
		}
		defer cleanup()

		if dir != target {
			t.Fatalf("got dir %q, want %q", dir, target)
		}
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permission bits are not enforced on Windows")
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("failed to stat %s: %v", dir, err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Errorf("directory %s mode = %04o, want 0700", dir, got)
		}
	})

	t.Run("default temp dir uses 0700 and cleans up", func(t *testing.T) {
		t.Setenv(GOMUTATION, "")

		dir, cleanup, err := ensureMutationDir("")
		if err != nil {
			t.Fatalf("ensureMutationDir(\"\") failed: %v", err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			cleanup()
			t.Fatalf("failed to stat %s: %v", dir, err)
		}
		if runtime.GOOS != "windows" {
			if got := info.Mode().Perm(); got != 0o700 {
				cleanup()
				t.Errorf("temp dir %s mode = %04o, want 0700", dir, got)
			}
		}
		cleanup()
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("expected cleanup to remove temp dir %s", dir)
		}
	})
}

func TestCLI_SubprocessFlagsAndExitCodes(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "selene-test-bin")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}

	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build selene binary: %v\n%s", err, out)
	}

	t.Run("version flag exits 0", func(t *testing.T) {
		out, err := exec.Command(binPath, "-version").CombinedOutput()
		if err != nil {
			t.Fatalf("-version failed: %v\n%s", err, out)
		}
		if !strings.HasPrefix(strings.TrimSpace(string(out)), "selene ") {
			t.Errorf("unexpected -version output: %q", string(out))
		}
	})

	t.Run("missing args exits 1 with usage", func(t *testing.T) {
		out, err := exec.Command(binPath).CombinedOutput()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("expected exit code 1, got err=%v\n%s", err, out)
		}
		if !strings.Contains(string(out), "Usage:") {
			t.Errorf("expected Usage text, got:\n%s", out)
		}
	})

	t.Run("negative timebox exits 2", func(t *testing.T) {
		out, err := exec.Command(binPath, "-timebox", "-1s", ".").CombinedOutput()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
			t.Fatalf("expected exit code 2, got err=%v\n%s", err, out)
		}
		if !strings.Contains(string(out), "duration must be positive") {
			t.Errorf("expected positive duration error, got:\n%s", out)
		}
	})

	t.Run("leading-dash arg after -- fails fast without executing", func(t *testing.T) {
		out, err := exec.Command(binPath, "--", "-toolexec=echo_should_not_run").CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit for leading-dash pattern, got output:\n%s", out)
		}
	})
}
