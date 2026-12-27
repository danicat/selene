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
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danicat/selene/internal/mutator"
)

// MockMutator always returns a single mutation that does nothing but count apply calls.
type MockMutator struct {
	NameVal string
}

func (m *MockMutator) Name() string { return m.NameVal }
func (m *MockMutator) Check(n ast.Node) []mutator.Mutation {
	return nil
}

// TestRun is an integration test for the Runner.
// It requires creating real files because `go test` and parsing rely on FS.
func TestRun(t *testing.T) {
	// Create a temp dir for the project
	tmpDir, err := os.MkdirTemp("", "selene-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// Create a Go module

	err = os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/test\n\ngo 1.20\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	// Create a source file
	src := `package main
func Add(a, b int) int {
	return a + b
}
`
	srcPath := filepath.Join(tmpDir, "main.go")
	err = os.WriteFile(srcPath, []byte(src), 0644)
	if err != nil {
		t.Fatal(err)
	}

	// Create a test file
	testSrc := `package main
import "testing"
func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fail()
	}
}
`
	testPath := filepath.Join(tmpDir, "main_test.go")
	err = os.WriteFile(testPath, []byte(testSrc), 0644)
	if err != nil {
		t.Fatal(err)
	}

	// Create mutation output dir
	mutDir, err := os.MkdirTemp("", "selene-mut")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(mutDir) }()

	// Config with ArithmeticMutator (should flip + to -)

	config := Config{
		Verbose:     true,
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
	}

	// Run
	// We use ./... pattern and set the command to run in the tmpDir
	// To do this faithfully to how Run works, we just pass the file path.
	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if report.Total != 1 {
		t.Errorf("expected 1 mutation, got %d", report.Total)
	}
	if report.Killed+report.Timeouts != 1 {
		t.Errorf("expected 1 killed/timeout mutation, got %d", report.Killed+report.Timeouts)
	}
}

func TestReportScore(t *testing.T) {
	tests := []struct {
		report Report
		want   float64
	}{
		{Report{Total: 0, Killed: 0, Timeouts: 0, Survived: 0}, 0},
		{Report{Total: 10, Killed: 5, Timeouts: 0, Survived: 5}, 50.0},
		{Report{Total: 10, Killed: 3, Timeouts: 2, Survived: 5}, 50.0},
		{Report{Total: 4, Killed: 4, Timeouts: 0, Survived: 0}, 100.0},
	}
	for _, tt := range tests {
		if got := tt.report.Score(); got != tt.want {
			t.Errorf("%+v.Score() = %v, want %v", tt.report, got, tt.want)
		}
	}
}

func TestRunErrors(t *testing.T) {
	// Test parse error
	tmpDir := t.TempDir()
	invalidFile := filepath.Join(tmpDir, "invalid.go")
	if err := os.WriteFile(invalidFile, []byte("package main\nfunc {"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := Run([]string{invalidFile}, Config{MutationDir: tmpDir})
	if err == nil {
		t.Error("expected error for invalid go file")
	}

	// Test absolute path error (empty filenames)
	_, err = Run([]string{}, Config{})
	if err == nil {
		t.Error("expected error for empty filenames")
	}
}

func TestParseGoTestOutput(t *testing.T) {

	input := []byte(`{"Time":"2023-10-26T10:00:00.000000Z","Action":"run","Package":"github.com/danicat/selene","Test":"TestExample"}
{"Time":"2023-10-26T10:00:00.100000Z","Action":"pass","Package":"github.com/danicat/selene","Test":"TestExample","Elapsed":0.1}
`)

	events, err := parseGoTestOutput(input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(events) != 2 {
		t.Errorf("expected 2 events, got %d", len(events))
	}

	if events[0].Action != "run" {
		t.Errorf("expected first event action to be 'run', got '%s'", events[0].Action)
	}

	if events[1].Action != "pass" {
		t.Errorf("expected second event action to be 'pass', got '%s'", events[1].Action)
	}

	expectedTime, _ := time.Parse(time.RFC3339, "2023-10-26T10:00:00.000000Z")
	if !events[0].Time.Equal(expectedTime) {
		t.Errorf("expected time %v, got %v", expectedTime, events[0].Time)
	}
}

func TestParseGoTestOutputError(t *testing.T) {
	_, err := parseGoTestOutput([]byte(`{"Action": "run"} invalid`))
	if err == nil {
		t.Error("expected error for invalid json")
	}
}

func TestRun_ParallelWorkers(t *testing.T) {
	tmpDir := t.TempDir()

	err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/parallel\n\ngo 1.20\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	src := `package parallel

func Add(a, b int) int {
	return a + b
}

func Sub(a, b int) int {
	return a - b
}

func Mul(a, b int) int {
	return a * b
}
`
	srcPath := filepath.Join(tmpDir, "math.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	testSrc := `package parallel

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fail()
	}
}

func TestSub(t *testing.T) {
	if Sub(5, 3) != 2 {
		t.Fail()
	}
}

func TestMul(t *testing.T) {
	if Mul(2, 3) != 6 {
		t.Fail()
	}
}
`
	testPath := filepath.Join(tmpDir, "math_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	mutDir := filepath.Join(tmpDir, "mut")
	config := Config{
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
		Workers:     4,
		Timeout:     5 * time.Second,
	}

	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run with 4 workers failed: %v", err)
	}

	if report.Total != 3 {
		t.Errorf("expected 3 mutations, got %d", report.Total)
	}
	if report.Killed != 3 {
		t.Errorf("expected 3 killed mutations, got %d", report.Killed)
	}
}

func TestRun_TimeoutHandling(t *testing.T) {
	tmpDir := t.TempDir()

	err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/spin\n\ngo 1.20\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	src := `package spin

import "time"

func Spin(loop bool) int {
	if loop {
		for {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return 42
}
`
	srcPath := filepath.Join(tmpDir, "spin.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	testSrc := `package spin

import "testing"

func TestSpin(t *testing.T) {
	if Spin(false) != 42 {
		t.Fail()
	}
}
`
	testPath := filepath.Join(tmpDir, "spin_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	mutDir := filepath.Join(tmpDir, "mut")
	config := Config{
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ReverseIfCond{}},
		Workers:     1,
		Timeout:     500 * time.Millisecond,
	}

	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run timeout test failed: %v", err)
	}

	if report.Timeouts != 1 {
		t.Errorf("expected 1 timeout mutation, got %d (killed: %d)", report.Timeouts, report.Killed)
	}
}

func TestRun_TargetedExecution(t *testing.T) {
	tmpDir := t.TempDir()

	err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/targeted\n\ngo 1.20\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	src := `package targeted

func FastAdd(a, b int) int {
	return a + b
}

func SlowMultiply(a, b int) int {
	return a * b
}
`
	srcPath := filepath.Join(tmpDir, "math.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	testSrc := `package targeted

import (
	"testing"
	"time"
)

func TestFastAdd(t *testing.T) {
	if FastAdd(1, 2) != 3 {
		t.Fail()
	}
}

func TestSlowMultiply(t *testing.T) {
	time.Sleep(50 * time.Millisecond)
	if SlowMultiply(2, 3) != 6 {
		t.Fail()
	}
}
`
	testPath := filepath.Join(tmpDir, "math_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	idx := NewMemoryTestIndex()
	idx.AddCoverage(srcPath, 3, 5, "TestFastAdd")
	idx.AddCoverage(srcPath, 7, 9, "TestSlowMultiply")

	mutDir := filepath.Join(tmpDir, "mut")
	config := Config{
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
		Workers:     2,
		Timeout:     5 * time.Second,
		TestIndex:   idx,
	}

	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run targeted failed: %v", err)
	}

	if report.Total != 2 {
		t.Errorf("expected 2 mutations, got %d", report.Total)
	}
	if report.Killed != 2 {
		t.Errorf("expected 2 killed mutations, got %d", report.Killed)
	}
}

func TestRun_DBPersistence(t *testing.T) {
	tmpDir := t.TempDir()

	err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/dbtest\n\ngo 1.20\n"), 0644)
	if err != nil {
		t.Fatal(err)
	}

	src := `package dbtest

func Incr(x int) int {
	return x + 1
}
`
	srcPath := filepath.Join(tmpDir, "calc.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	testSrc := `package dbtest

import "testing"

func TestIncr(t *testing.T) {
	if Incr(2) != 3 {
		t.Fail()
	}
}
`
	testPath := filepath.Join(tmpDir, "calc_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(tmpDir, "testquery.db")
	mutDir := filepath.Join(tmpDir, "mut")

	config := Config{
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
		Workers:     1,
		Timeout:     5 * time.Second,
		DBPath:      dbPath,
	}

	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run with DB persistence failed: %v", err)
	}

	db := NewDatabase(dbPath)
	summary, err := db.QuerySummary()
	if err != nil {
		t.Fatalf("QuerySummary failed: %v", err)
	}

	if summary.TotalMutations != report.Total {
		t.Errorf("DB total (%d) != report total (%d)", summary.TotalMutations, report.Total)
	}
	if summary.Killed != report.Killed {
		t.Errorf("DB killed (%d) != report killed (%d)", summary.Killed, report.Killed)
	}
}

func TestRun_SwitchCaseCoverageAndSubtestPruning(t *testing.T) {
	tmpDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/fogtest\n\ngo 1.20\n"), 0644); err != nil {
		t.Fatal(err)
	}

	src := `package fogtest

func ClassifyFogIndex(score float64) string {
	switch {
	case score < 11:
		return "accessible"
	case score <= 15:
		return "ideal"
	case score <= 18:
		return "academic"
	default:
		return "complex"
	}
}

func ChainedBool(a, b, c bool) bool {
	return a && b && c
}
`
	srcPath := filepath.Join(tmpDir, "fog.go")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	testSrc := `package fogtest

import "testing"

func TestClassifyFogIndex(t *testing.T) {
	cases := []struct {
		name  string
		score float64
		want  string
	}{
		{"accessible", 10, "accessible"},
		{"boundary_11", 11, "ideal"},
		{"boundary_15", 15, "ideal"},
		{"boundary_18", 18, "academic"},
		{"complex", 20, "complex"},
		{"zero_kill_extra", 25, "complex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyFogIndex(tc.score); got != tc.want {
				t.Fatalf("ClassifyFogIndex(%v) = %q, want %q", tc.score, got, tc.want)
			}
		})
	}
}

func TestChainedBool(t *testing.T) {
	if !ChainedBool(true, true, true) {
		t.Fatal("expected true")
	}
	if ChainedBool(true, false, true) {
		t.Fatal("expected false")
	}
	if ChainedBool(true, true, false) {
		t.Fatal("expected false")
	}
}
`
	testPath := filepath.Join(tmpDir, "fog_test.go")
	if err := os.WriteFile(testPath, []byte(testSrc), 0644); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(tmpDir, "testquery.db")
	mutDir := filepath.Join(tmpDir, "mut")

	config := Config{
		MutationDir: mutDir,
		Mutators: []mutator.Mutator{
			&mutator.ComparisonMutator{},
			&mutator.ConditionalsBoundaryMutator{},
			&mutator.BooleanMutator{},
		},
		Workers: 2,
		Timeout: 5 * time.Second,
		DBPath:  dbPath,
	}

	report, err := Run([]string{srcPath}, config)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Verify 0 uncovered mutations (all switch case conditions are covered!)
	if report.Uncovered != 0 {
		t.Errorf("expected 0 uncovered mutations on switch/case clauses, got %d", report.Uncovered)
	}

	// Verify 2 BooleanMutator mutations on `a && b && c` + 6 comparison/boundary mutations on the 3 switch cases = 8 total
	if report.Total != 8 {
		t.Errorf("expected 8 total mutations (6 switch case + 2 chained bool), got %d", report.Total)
	}

	sqlDB, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	// Verify parent container "TestClassifyFogIndex" is pruned from selene.killed_by
	rows, err := sqlDB.Query("SELECT id, file, package, function_name, killed_by FROM selene WHERE status = 'killed'")
	if err != nil {
		t.Fatalf("query selene failed: %v", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id, file, pkg, fnName, killedBy string
		if err := rows.Scan(&id, &file, &pkg, &fnName, &killedBy); err != nil {
			t.Fatalf("scan selene row failed: %v", err)
		}
		if file != "fog.go" {
			t.Errorf("expected workspace-relative file 'fog.go', got %q", file)
		}
		if pkg != "example.com/fogtest" {
			t.Errorf("expected package 'example.com/fogtest', got %q", pkg)
		}
		if fnName != "ClassifyFogIndex" && fnName != "ChainedBool" {
			t.Errorf("expected function_name ClassifyFogIndex or ChainedBool, got %q", fnName)
		}
		for part := range strings.SplitSeq(killedBy, ",") {
			if part == "TestClassifyFogIndex" {
				t.Errorf("parent container TestClassifyFogIndex should be pruned from killed_by, got %q for %s", killedBy, id)
			}
		}
	}
}

func TestClassifyGoTestOutcome(t *testing.T) {
	t.Run("Go 1.24+ JSON build-fail classified as killed build failure", func(t *testing.T) {
		events := []TestEvent{
			{Action: "build-output", Package: "example.com/p", Output: "# example.com/p\n"},
			{Action: "build-fail"},
			{Action: "fail", Package: "example.com/p", FailedBuild: "example.com/p"},
		}
		status, bFailures, killedBy, _ := classifyGoTestOutcome(events, errors.New("exit status 1"), nil, false)
		if status != "killed" || bFailures != 1 || len(killedBy) != 0 {
			t.Fatalf("got (%q, %d, %v), want (killed, 1, [])", status, bFailures, killedBy)
		}
	})

	t.Run("package-level fail without Test (init panic) classified as killed", func(t *testing.T) {
		events := []TestEvent{
			{Action: "start", Package: "example.com/p"},
			{Action: "output", Package: "example.com/p", Output: "panic: broken init\n"},
			{Action: "fail", Package: "example.com/p"},
		}
		status, bFailures, killedBy, _ := classifyGoTestOutcome(events, errors.New("exit status 2"), nil, false)
		if status != "killed" || bFailures != 0 || len(killedBy) != 0 {
			t.Fatalf("got (%q, %d, %v), want (killed, 0, [])", status, bFailures, killedBy)
		}
	})

	t.Run("non-zero cmdErr with no fail events classified as killed build failure", func(t *testing.T) {
		status, bFailures, _, _ := classifyGoTestOutcome(nil, errors.New("exit status 2"), nil, false)
		if status != "killed" || bFailures != 1 {
			t.Fatalf("got (%q, %d), want (killed, 1)", status, bFailures)
		}
	})

	t.Run("parse error classified as killed build failure", func(t *testing.T) {
		status, bFailures, _, _ := classifyGoTestOutcome(nil, errors.New("exit status 1"), errors.New("bad json"), false)
		if status != "killed" || bFailures != 1 {
			t.Fatalf("got (%q, %d), want (killed, 1)", status, bFailures)
		}
	})

	t.Run("timeout classified as killed (timeout)", func(t *testing.T) {
		status, bFailures, _, _ := classifyGoTestOutcome(nil, errors.New("deadline"), nil, true)
		if status != "killed (timeout)" || bFailures != 0 {
			t.Fatalf("got (%q, %d), want (killed (timeout), 0)", status, bFailures)
		}
	})

	t.Run("passing events with nil cmdErr classified as survived", func(t *testing.T) {
		events := []TestEvent{
			{Action: "run", Package: "example.com/p", Test: "TestOK"},
			{Action: "pass", Package: "example.com/p", Test: "TestOK"},
			{Action: "pass", Package: "example.com/p"},
		}
		status, bFailures, killedBy, executed := classifyGoTestOutcome(events, nil, nil, false)
		if status != "survived" || bFailures != 0 || len(killedBy) != 0 || len(executed) != 2 {
			t.Fatalf("got (%q, %d, %v, %v), want (survived, 0, [], len=2)", status, bFailures, killedBy, executed)
		}
	})
}

func TestRun_BuildFailAndInitPanicNotMisclassifiedAsSurvived(t *testing.T) {
	t.Run("compile-breaking mutation (build-fail JSON) is killed with BuildFailures=1", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/buildfail\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// ArithmeticMutator flips string "+" to "-" which fails compilation and emits Go 1.24+ JSON build-fail events.
		srcPath := filepath.Join(dir, "concat.go")
		if err := os.WriteFile(srcPath, []byte("package buildfail\n\nfunc Concat(a, b string) string {\n\treturn a + b\n}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "concat_test.go"), []byte("package buildfail\n\nimport \"testing\"\n\nfunc TestConcat(t *testing.T) {\n\tif Concat(\"a\", \"b\") != \"ab\" {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		report, err := Run([]string{srcPath}, Config{
			MutationDir: filepath.Join(t.TempDir(), "mut"),
			Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
			Workers:     1,
			Timeout:     5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if report.Total != 1 || report.Killed != 1 || report.BuildFailures != 1 || report.Survived != 0 {
			t.Fatalf("got Total=%d Killed=%d BuildFailures=%d Survived=%d, want Total=1 Killed=1 BuildFailures=1 Survived=0",
				report.Total, report.Killed, report.BuildFailures, report.Survived)
		}
	})

	t.Run("package init panic (package-level fail with Test==\"\") is killed, not survived", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/initpanic\n\ngo 1.24\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		srcPath := filepath.Join(dir, "init.go")
		src := `package initpanic

var ready = true

func init() {
	if !ready {
		panic("init failed")
	}
}

func Ready() bool { return ready }
`
		if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		testSrc := `package initpanic

import "testing"

func TestReady(t *testing.T) {
	if !Ready() {
		t.Fatal("not ready")
	}
}
`
		if err := os.WriteFile(filepath.Join(dir, "init_test.go"), []byte(testSrc), 0o600); err != nil {
			t.Fatal(err)
		}

		report, err := Run([]string{srcPath}, Config{
			MutationDir: filepath.Join(t.TempDir(), "mut"),
			Mutators:    []mutator.Mutator{&mutator.ReverseIfCond{}},
			Workers:     1,
			Timeout:     5 * time.Second,
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if report.Total != 1 || report.Killed != 1 || report.Survived != 0 {
			t.Fatalf("got Total=%d Killed=%d Survived=%d, want Total=1 Killed=1 Survived=0",
				report.Total, report.Killed, report.Survived)
		}
	})
}

func TestEnclosingFuncName_IncludesReceiver(t *testing.T) {
	src := `package sample

type A struct{}
type B struct{}
type Box[T any, U any] struct{}

func Plain() int { return 1 }
func (a A) String() string { return "a" }
func (b *B) String() string { return "b" }
func (x *Box[T, U]) Get() int { return 2 }
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "sample.go", src, 0)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}

	got := make([]string, 0, 4)
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			got = append(got, enclosingFuncName(file, fn.Body.Lbrace))
		}
	}
	want := []string{"Plain", "(A).String", "(*B).String", "(*Box[T, U]).Get"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("decl[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRun_SurfacesWorkerDirError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/workererr\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(dir, "calc.go")
	if err := os.WriteFile(srcPath, []byte("package workererr\n\nfunc Add(a, b int) int { return a + b }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mutDir := filepath.Join(t.TempDir(), "mut")
	if err := os.MkdirAll(mutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Block worker-0 directory creation with a regular file at that exact path.
	if err := os.WriteFile(filepath.Join(mutDir, "worker-0"), []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}

	idx := NewMemoryTestIndex()
	idx.AddCoverage(srcPath, 1, 5, "TestAdd")

	_, err := Run([]string{srcPath}, Config{
		MutationDir: mutDir,
		Mutators:    []mutator.Mutator{&mutator.ArithmeticMutator{}},
		Workers:     1,
		Timeout:     5 * time.Second,
		TestIndex:   idx,
	})
	if err == nil {
		t.Fatalf("expected Run to surface worker directory creation error, got nil")
	}
	if !strings.Contains(err.Error(), "worker 0 failed to create directory") {
		t.Errorf("expected worker directory error, got: %v", err)
	}
}

func TestRun_SkipsNonExecutableImportsAndStructTags(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/filtertest\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	src := `package filtertest

import (
	"encoding/json"
	"strings"
)

type User struct {
	Name string ` + "`json:\"name\"`" + `
	Role string ` + "`json:\"role\"`" + `
}

var defaultRole = "member"

func Encode(name string) (string, error) {
	wrapper := struct {
		User
		Tag string ` + "`json:\"tag\"`" + `
	}{
		User: User{Name: strings.TrimSpace(name), Role: defaultRole},
		Tag:  "v1",
	}
	b, err := json.Marshal(wrapper)
	return string(b), err
}
`
	srcPath := filepath.Join(dir, "user.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	testSrc := `package filtertest

import (
	"strings"
	"testing"
)

func TestEncode(t *testing.T) {
	out, err := Encode(" alice ")
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if !strings.Contains(out, "\"member\"") || !strings.Contains(out, "\"v1\"") {
		t.Fatalf("unexpected encoded output: %s", out)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "user_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := Run([]string{srcPath}, Config{
		MutationDir: filepath.Join(t.TempDir(), "mut"),
		Mutators:    []mutator.Mutator{&mutator.StringLiteralMutator{}},
		Workers:     2,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Fixture has 2 import paths + 3 struct tags (5 non-executable) + 2 executable strings ("member", "v1").
	// Only the 2 executable strings should enter the mutation denominator.
	if report.Total != 2 {
		t.Fatalf("expected Total=2 (only executable strings), got %d (killed=%d, survived=%d, uncovered=%d)",
			report.Total, report.Killed, report.Survived, report.Uncovered)
	}
	if report.Killed != 1 && report.Killed != 2 {
		t.Errorf("expected executable strings to be tested/killed, got killed=%d uncovered=%d", report.Killed, report.Uncovered)
	}
	// Note: package-level var `defaultRole = "member"` is evaluated at package init (uncovered by per-test line cover),
	// while `"v1"` inside Encode is covered and killed by TestEncode. Verify zero non-executable mutations appeared.
	if report.Survived != 0 {
		t.Errorf("expected 0 survived mutations, got %d", report.Survived)
	}
}
