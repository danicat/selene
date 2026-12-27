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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"io"
	"log"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danicat/selene/internal/mutator"
)

const mutationDirPerm = 0o700

type TestEvent struct {
	Time        time.Time
	Action      string
	Package     string
	Test        string
	Elapsed     float64
	Output      string
	FailedBuild string
}

type ParsedFile struct {
	Path string
	File *ast.File
	Fset *token.FileSet
}

type Config struct {
	Verbose     bool
	MutationDir string
	Mutators    []mutator.Mutator
	Workers     int
	Seed        int64
	Shuffle     bool
	Timeout     time.Duration
	DBPath      string
	TestIndex   TestIndex
	Timebox     time.Duration
}

type Report struct {
	Total                  int
	Killed                 int
	Timeouts               int
	Survived               int
	Uncovered              int
	Excluded               int
	BuildFailures          int
	TimeboxDuration        time.Duration            // configured timebox (0 if none)
	TimeboxExpired         bool                     // true if run was terminated by timebox
	RemainingTasks         int                      // number of mutation tasks that were not executed due to timebox
	TotalDiscovered        int                      // total candidate mutations found across the codebase
	TestKills              map[string][]string      // test name -> list of mutation IDs
	ExecutedTests          map[string]bool          // all executed test/subtest names
	PackageTestKills       map[PackageTest][]string // (package, test_name) -> list of mutation IDs
	ExecutedPackageTests   map[PackageTest]bool     // all executed (package, test_name) pairs
	DiscoveredPackageTests []PackageTest            // all discovered (package, test_name) pairs
	Stats                  *TestStats               // pre-computed package-scoped test stats
	ExcludedList           []ExcludedMutant         // analytics on excluded mutations
}

func (r Report) Score() float64 {
	if r.Total == 0 {
		return 0
	}
	return float64(r.Killed+r.Timeouts) / float64(r.Total) * 100
}

// DefaultMutators returns all registered mutators.
func DefaultMutators() []mutator.Mutator {
	return []mutator.Mutator{
		&mutator.ReverseIfCond{},
		&mutator.ArithmeticMutator{},
		&mutator.ComparisonMutator{},
		&mutator.BooleanMutator{},
		&mutator.ConditionalsBoundaryMutator{},
		&mutator.IncrementDecrementMutator{},
		&mutator.BooleanLiteralMutator{},
		&mutator.IntegerLiteralMutator{},
		&mutator.StringLiteralMutator{},
		&mutator.AssignmentMutator{},
		&mutator.BitwiseMutator{},
	}
}

// findModuleRoot looks for the directory containing go.mod starting from dir.
func findModuleRoot(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	for {
		if _, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil {
			return abs
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			break
		}
		abs = parent
	}
	return dir
}

// workspaceRelPath converts filename into a slash-separated path relative to the Go module root.
func workspaceRelPath(filename string) string {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return filepath.ToSlash(filepath.Clean(filename))
	}
	modRoot := findModuleRoot(filepath.Dir(abs))
	if modRoot != "" {
		if rel, err := filepath.Rel(modRoot, abs); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(filepath.Clean(filename))
}

// enclosingFuncName returns the function or receiver-qualified method name of
// the *ast.FuncDecl enclosing pos (e.g. "Foo", "(A).String", "(*B).String").
func enclosingFuncName(file *ast.File, pos token.Pos) string {
	if file == nil {
		return ""
	}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok {
			if pos >= fn.Pos() && pos <= fn.End() && fn.Name != nil {
				if fn.Recv != nil && len(fn.Recv.List) > 0 {
					if recv := types.ExprString(fn.Recv.List[0].Type); recv != "" {
						return fmt.Sprintf("(%s).%s", recv, fn.Name.Name)
					}
				}
				return fn.Name.Name
			}
		}
	}
	return ""
}

// switchCaseInfo holds line bounds when a mutation position lies inside a case/comm clause condition.
type switchCaseInfo struct {
	switchStartLine int
	switchEndLine   int
	bodyFirstLine   int // 0 if case body is empty
}

// findEnclosingCaseCondition checks if mutPos is inside the condition header of a CaseClause or CommClause
// (`cc.Case <= mutPos <= cc.Colon`) and returns the line bounds of the enclosing switch/select statement.
func findEnclosingCaseCondition(pf *ParsedFile, mutPos token.Pos) (switchCaseInfo, bool) {
	if pf == nil || pf.File == nil || pf.Fset == nil {
		return switchCaseInfo{}, false
	}
	var info switchCaseInfo
	found := false

	checkBlock := func(swPos, swEnd token.Pos, list []ast.Stmt) {
		for _, stmt := range list {
			switch cc := stmt.(type) {
			case *ast.CaseClause:
				if mutPos >= cc.Case && mutPos <= cc.Colon {
					info.switchStartLine = pf.Fset.Position(swPos).Line
					info.switchEndLine = pf.Fset.Position(swEnd).Line
					if len(cc.Body) > 0 {
						info.bodyFirstLine = pf.Fset.Position(cc.Body[0].Pos()).Line
					}
					found = true
					return
				}
			case *ast.CommClause:
				if mutPos >= cc.Case && mutPos <= cc.Colon {
					info.switchStartLine = pf.Fset.Position(swPos).Line
					info.switchEndLine = pf.Fset.Position(swEnd).Line
					if len(cc.Body) > 0 {
						info.bodyFirstLine = pf.Fset.Position(cc.Body[0].Pos()).Line
					}
					found = true
					return
				}
			}
		}
	}

	ast.Inspect(pf.File, func(n ast.Node) bool {
		if found || n == nil {
			return !found
		}
		switch sw := n.(type) {
		case *ast.SwitchStmt:
			if mutPos >= sw.Pos() && mutPos <= sw.End() && sw.Body != nil {
				checkBlock(sw.Pos(), sw.End(), sw.Body.List)
			}
		case *ast.TypeSwitchStmt:
			if mutPos >= sw.Pos() && mutPos <= sw.End() && sw.Body != nil {
				checkBlock(sw.Pos(), sw.End(), sw.Body.List)
			}
		case *ast.SelectStmt:
			if mutPos >= sw.Pos() && mutPos <= sw.End() && sw.Body != nil {
				checkBlock(sw.Pos(), sw.End(), sw.Body.List)
			}
		}
		return !found
	})
	return info, found
}

// isMutationCovered checks whether the mutated line is covered, accounting for Go's coverprofile
// behavior on switch/case and select/case clauses where the case condition line lies between blocks.
func isMutationCovered(idx TestIndex, pf *ParsedFile, filename string, mutPos token.Pos, line int) bool {
	if idx == nil {
		return true
	}
	if idx.IsCovered(filename, line) {
		return true
	}
	info, ok := findEnclosingCaseCondition(pf, mutPos)
	if !ok {
		return false
	}
	// 1. If the first statement of this case's body is covered, the case condition was definitely evaluated.
	if info.bodyFirstLine > 0 && idx.IsCovered(filename, info.bodyFirstLine) {
		return true
	}
	// 2. If lines both at/before this case (e.g. switch header) and at/after this case (e.g. later case or default)
	// within the same switch statement are covered, control flow passed through this case condition.
	covBefore := false
	for l := info.switchStartLine; l <= line; l++ {
		if idx.IsCovered(filename, l) {
			covBefore = true
			break
		}
	}
	if !covBefore {
		return false
	}
	for l := line; l <= info.switchEndLine; l++ {
		if idx.IsCovered(filename, l) {
			return true
		}
	}
	return false
}

// coveringTestsForMutation returns all covering tests for a mutation, falling back to tests covering
// the enclosing switch/select statement when the mutation is on a case condition line.
func coveringTestsForMutation(idx TestIndex, pf *ParsedFile, filename string, mutPos token.Pos, line int) []string {
	if idx == nil {
		return nil
	}
	tests := idx.GetCoveringTests(filename, line)
	if len(tests) > 0 {
		return tests
	}
	info, ok := findEnclosingCaseCondition(pf, mutPos)
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	if info.bodyFirstLine > 0 {
		for _, t := range idx.GetCoveringTests(filename, info.bodyFirstLine) {
			seen[t] = true
		}
	}
	if len(seen) == 0 {
		for l := info.switchStartLine; l <= info.switchEndLine; l++ {
			for _, t := range idx.GetCoveringTests(filename, l) {
				seen[t] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

type mutationResult struct {
	status        string // "killed", "survived", "uncovered", "killed (timeout)", "build_failure", "excluded"
	mutID         string
	mutator       string
	filename      string
	pkgPath       string
	funcName      string
	line          int
	col           int
	reason        string
	buildFailures int
	killedBy      []string
	executed      []string
}

// Run executes the mutation testing process.
func Run(patterns []string, config Config) (*Report, error) {
	if len(patterns) == 0 {
		return nil, fmt.Errorf("no patterns provided")
	}

	if config.Workers <= 0 {
		config.Workers = runtime.NumCPU()
	}

	if config.Timeout <= 0 {
		config.Timeout = 10 * time.Second
	}

	if config.Seed == 0 {
		config.Seed = time.Now().UnixNano()
	}
	r := rand.New(rand.NewSource(config.Seed))

	if len(config.Mutators) == 0 {
		config.Mutators = DefaultMutators()
	}

	if config.Verbose {
		fmt.Printf("Seed: %d\n", config.Seed)
		if config.Shuffle {
			fmt.Println("Shuffle: enabled")
		}
		if config.Timebox > 0 {
			fmt.Printf("Timebox: %v\n", config.Timebox)
		}
	}

	// 1. Path Resolution via ResolveTargets
	targets, filenames, err := ResolveTargets(patterns)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve targets: %w", err)
	}

	if len(filenames) == 0 {
		return nil, fmt.Errorf("no files found to mutate")
	}

	// Map file and directory paths to their Go package ImportPath
	pkgByDir := make(map[string]string, len(targets))
	pkgByFile := make(map[string]string)
	for _, tgt := range targets {
		if absDir, err := filepath.Abs(tgt.Dir); err == nil {
			pkgByDir[absDir] = tgt.ImportPath
		}
		pkgByDir[filepath.Clean(tgt.Dir)] = tgt.ImportPath
		for _, gf := range tgt.GoFiles {
			if absGF, err := filepath.Abs(gf); err == nil {
				pkgByFile[absGF] = tgt.ImportPath
			}
			pkgByFile[filepath.Clean(gf)] = tgt.ImportPath
		}
	}
	resolvePkgForFile := func(f string) string {
		if absF, err := filepath.Abs(f); err == nil {
			if p, ok := pkgByFile[absF]; ok {
				return p
			}
			if p, ok := pkgByDir[filepath.Dir(absF)]; ok {
				return p
			}
		}
		if p, ok := pkgByFile[filepath.Clean(f)]; ok {
			return p
		}
		if p, ok := pkgByDir[filepath.Dir(filepath.Clean(f))]; ok {
			return p
		}
		if len(targets) == 1 {
			return targets[0].ImportPath
		}
		return ""
	}

	if config.Shuffle {
		r.Shuffle(len(filenames), func(i, j int) {
			filenames[i], filenames[j] = filenames[j], filenames[i]
		})
	}

	// Setup mutation directory if empty
	if config.MutationDir == "" {
		tmpDir, err := os.MkdirTemp("", "selene-run")
		if err != nil {
			return nil, fmt.Errorf("failed to create temp mutation dir: %w", err)
		}
		config.MutationDir = tmpDir
		defer func() { _ = os.RemoveAll(tmpDir) }()
	} else {
		if err := os.MkdirAll(config.MutationDir, mutationDirPerm); err != nil {
			return nil, fmt.Errorf("failed to create mutation dir: %w", err)
		}
	}

	var ctx context.Context
	var cancel context.CancelFunc
	if config.Timebox > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), config.Timebox)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()

	// 2. Generate Per-Test Coverage Index
	var memTestIndex *MemoryTestIndex
	if config.TestIndex == nil {
		if config.Verbose {
			log.Println("profiling test coverage...")
		}
		baselineTimeout := max(config.Timeout, defaultCoverageTestTimeout)
		testIndex, err := BuildCoverageIndex(ctx, targets, config.Workers, config.MutationDir, baselineTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("timebox (%v) expired during baseline test coverage profiling", config.Timebox)
			}
			return nil, fmt.Errorf("coverage profiling failed: %w", err)
		}
		config.TestIndex = testIndex
		memTestIndex = testIndex
	} else if mti, ok := config.TestIndex.(*MemoryTestIndex); ok {
		memTestIndex = mti
	}

	// 3. Mutation Pipeline
	type task struct {
		pf          *ParsedFile
		absFilename string
		relFilename string
		pkgPath     string
		funcName    string
		mut         mutator.Mutation
		mutator     string
	}

	var taskList []task
	var earlyResults []mutationResult
	totalDiscovered := 0

	// Generator (Producer)
	for _, filename := range filenames {
		if config.Verbose {
			log.Printf("processing file: %s", filename)
		}
		pf, err := parseFile(filename)

		if err != nil {
			if config.Verbose {
				log.Printf("failed to parse file %s: %v", filename, err)
			}
			continue
		}

		relFile := workspaceRelPath(filename)
		pkgPath := resolvePkgForFile(filename)
		exclusions := mutator.BuildDestructiveExclusionSet(pf.File, pf.Fset)
		nonExecutable := mutator.BuildNonExecutableSet(pf.File)
		fileSeq := 0

		ast.Inspect(pf.File, func(n ast.Node) bool {
			if n == nil || nonExecutable[n] {
				return true
			}
			for _, m := range config.Mutators {
				muts := m.Check(n)
				for _, mut := range muts {
					totalDiscovered++
					mut.ID = fmt.Sprintf("%s:%s:%d", relFile, mut.ID, fileSeq)
					fileSeq++
					pos := pf.Fset.Position(mut.Pos)
					funcName := enclosingFuncName(pf.File, mut.Pos)

					// Check if this AST node is excluded for safety
					if reason, isExcluded := exclusions[n]; isExcluded {
						earlyResults = append(earlyResults, mutationResult{
							status:   "excluded",
							mutID:    mut.ID,
							mutator:  m.Name(),
							filename: relFile,
							pkgPath:  pkgPath,
							funcName: funcName,
							line:     pos.Line,
							col:      pos.Column,
							reason:   reason,
							killedBy: []string{reason},
						})
						continue
					}

					if !isMutationCovered(config.TestIndex, pf, filename, mut.Pos, pos.Line) {
						earlyResults = append(earlyResults, mutationResult{
							status:   "uncovered",
							mutID:    mut.ID,
							mutator:  m.Name(),
							filename: relFile,
							pkgPath:  pkgPath,
							funcName: funcName,
							line:     pos.Line,
							col:      pos.Column,
						})
						continue
					}
					taskList = append(taskList, task{
						pf:          pf,
						absFilename: filename,
						relFilename: relFile,
						pkgPath:     pkgPath,
						funcName:    funcName,
						mut:         mut,
						mutator:     m.Name(),
					})
				}
			}
			return true
		})
	}

	if config.Shuffle {
		r.Shuffle(len(taskList), func(i, j int) {
			taskList[i], taskList[j] = taskList[j], taskList[i]
		})
	}

	tasks := make(chan task, config.Workers*2)
	results := make(chan mutationResult, config.Workers*2)

	// Collector (Reducer)
	finalReport := make(chan *Report)
	var allMutationResults []mutationResult
	var mutResultsMu sync.Mutex

	go func() {
		report := &Report{
			TestKills:            make(map[string][]string),
			ExecutedTests:        make(map[string]bool),
			PackageTestKills:     make(map[PackageTest][]string),
			ExecutedPackageTests: make(map[PackageTest]bool),
		}
		for res := range results {
			mutResultsMu.Lock()
			allMutationResults = append(allMutationResults, res)
			mutResultsMu.Unlock()

			for _, t := range res.executed {
				report.ExecutedTests[t] = true
				report.ExecutedPackageTests[PackageTest{Package: res.pkgPath, TestName: t}] = true
			}

			report.Total++
			displayStatus := res.status
			switch res.status {
			case "killed":
				report.Killed++
				for _, test := range res.killedBy {
					report.TestKills[test] = append(report.TestKills[test], res.mutID)
					pt := PackageTest{Package: res.pkgPath, TestName: test}
					report.PackageTestKills[pt] = append(report.PackageTestKills[pt], res.mutID)
				}
			case "killed (timeout)":
				report.Timeouts++
			case "survived":
				report.Survived++
			case "uncovered":
				report.Uncovered++
				displayStatus = "survived (uncovered)"
			case "excluded":
				report.Excluded++
				report.ExcludedList = append(report.ExcludedList, ExcludedMutant{
					MutantID: res.mutID,
					Mutator:  res.mutator,
					File:     res.filename,
					Line:     res.line,
					Col:      res.col,
					Reason:   res.reason,
				})
				displayStatus = fmt.Sprintf("safety-excluded (%s)", res.reason)
			}

			report.BuildFailures += res.buildFailures

			if config.Verbose {
				fmt.Printf("%s-%s:%d:%d: %s", res.mutID, res.filename, res.line, res.col, displayStatus)
				if len(res.killedBy) > 0 {
					fmt.Printf(" (Killed by: %s)", strings.Join(res.killedBy, ", "))
				}
				fmt.Println()
			}
		}
		finalReport <- report
	}()

	var astMu sync.Mutex
	var workerErrMu sync.Mutex
	var workerErr error
	recordWorkerErr := func(err error) {
		workerErrMu.Lock()
		if workerErr == nil {
			workerErr = err
		}
		workerErrMu.Unlock()
		cancel()
	}

	// Workers
	var wg sync.WaitGroup
	for i := 0; i < config.Workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			workerDir := filepath.Join(config.MutationDir, fmt.Sprintf("worker-%d", workerID))
			if err := os.MkdirAll(workerDir, mutationDirPerm); err != nil {
				recordWorkerErr(fmt.Errorf("worker %d failed to create directory %s: %w", workerID, workerDir, err))
				return
			}
			defer func() { _ = os.RemoveAll(workerDir) }()

			overlayPath := filepath.Join(workerDir, "overlay.json")

			for t := range tasks {
				if ctx.Err() != nil {
					break
				}

				mutatedFile := filepath.Join(workerDir, filepath.Base(t.absFilename))
				var pos token.Position
				var writeErr error

				astMu.Lock()
				t.mut.Apply()
				pos = t.pf.Fset.Position(t.mut.Pos)
				writeErr = writeAST(mutatedFile, t.pf.Fset, t.pf.File)
				t.mut.Revert()
				astMu.Unlock()

				if writeErr != nil {
					recordWorkerErr(fmt.Errorf("worker %d failed to write mutated file %s: %w", workerID, mutatedFile, writeErr))
					return
				}

				absOrig, _ := filepath.Abs(t.absFilename)
				overlays := map[string]string{absOrig: mutatedFile}
				if err := createOverlayFile(overlayPath, overlays); err != nil {
					recordWorkerErr(fmt.Errorf("worker %d failed to create overlay %s: %w", workerID, overlayPath, err))
					return
				}

				pkgDir := filepath.Dir(absOrig)

				// Targeted test filtering: run only tests that cover this mutated line
				runFilter := ""
				if config.TestIndex != nil {
					coveringTests := coveringTestsForMutation(config.TestIndex, t.pf, t.absFilename, t.mut.Pos, pos.Line)
					if len(coveringTests) > 0 {
						runFilter = BuildRunFilter(coveringTests)
					}
				}

				testTimeout := config.Timeout

				testCtx, testCancel := context.WithTimeout(ctx, testTimeout)
				testRes := runGoTest(testCtx, pkgDir, overlayPath, runFilter)
				timedOut := testCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
				testCancel()

				if ctx.Err() != nil {
					// Timebox expired or worker error cancelled run; do not record partial result
					break
				}

				status, bFailures, killedBy, executed := classifyGoTestOutcome(testRes.events, testRes.cmdErr, testRes.parseErr, timedOut)

				results <- mutationResult{
					status:        status,
					mutID:         t.mut.ID,
					mutator:       t.mutator,
					filename:      t.relFilename,
					pkgPath:       t.pkgPath,
					funcName:      t.funcName,
					line:          pos.Line,
					col:           pos.Column,
					buildFailures: bFailures,
					killedBy:      killedBy,
					executed:      executed,
				}
			}
		}(i)
	}

	// Stream tasks to workers
	go func() {
		defer close(tasks)
		for _, t := range taskList {
			select {
			case <-ctx.Done():
				return
			case tasks <- t:
			}
		}
	}()

	wg.Wait()

	if workerErr != nil {
		close(results)
		<-finalReport
		return nil, workerErr
	}

	expired := ctx.Err() != nil
	if !expired {
		for _, er := range earlyResults {
			results <- er
		}
	}
	close(results)
	rep := <-finalReport

	if expired {
		rep.TimeboxExpired = true
		rep.TimeboxDuration = config.Timebox
		rep.TotalDiscovered = totalDiscovered
		rep.RemainingTasks = totalDiscovered - rep.Total
	} else {
		rep.TotalDiscovered = rep.Total
	}

	// Collect all discovered (package, test_name) pairs from:
	// 1. MemoryTestIndex baseline profiling (-test.v subtests + top-level tests)
	// 2. DiscoverTests(target.Dir) top-level tests per target package
	// 3. all_tests table in config.DBPath (if present and scoped to target packages)
	// 4. ExecutedPackageTests during mutation runs
	targetPkgSet := make(map[string]bool, len(targets))
	for _, tgt := range targets {
		targetPkgSet[tgt.ImportPath] = true
	}

	var discoveredPkgTests []PackageTest
	if memTestIndex != nil {
		discoveredPkgTests = append(discoveredPkgTests, memTestIndex.DiscoveredTests()...)
	}
	if !expired {
		for _, target := range targets {
			tests, err := DiscoverTests(target.Dir)
			if err == nil {
				for _, tn := range tests {
					discoveredPkgTests = append(discoveredPkgTests, PackageTest{
						Package:  target.ImportPath,
						TestName: tn,
					})
				}
			}
		}
	}
	if config.DBPath != "" {
		if dbTests, err := ReadAllTestsFromDB(config.DBPath); err == nil {
			for _, pt := range dbTests {
				if len(targetPkgSet) == 0 || targetPkgSet[pt.Package] {
					discoveredPkgTests = append(discoveredPkgTests, pt)
				}
			}
		}
	}
	for pt := range rep.ExecutedPackageTests {
		discoveredPkgTests = append(discoveredPkgTests, pt)
	}

	rep.DiscoveredPackageTests = ExtractLeafPackageTests(discoveredPkgTests)
	testRecords, pkgStats := BuildTestRecords(discoveredPkgTests, rep.ExecutedPackageTests, rep.PackageTestKills)
	rep.Stats = &pkgStats

	// Save to SQLite database if requested
	if config.DBPath != "" {
		db := NewDatabase(config.DBPath)
		var mutRecords []MutationRecord
		for _, r := range allMutationResults {
			dbStatus := r.status
			if dbStatus == "killed (timeout)" {
				dbStatus = "timeout"
			}
			mutRecords = append(mutRecords, MutationRecord{
				ID:           r.mutID,
				Mutator:      r.mutator,
				File:         r.filename,
				Package:      r.pkgPath,
				FunctionName: r.funcName,
				Line:         r.line,
				Col:          r.col,
				Status:       dbStatus,
				KilledBy:     r.killedBy,
			})
		}

		if err := db.SaveResults(mutRecords, testRecords); err != nil {
			return rep, fmt.Errorf("failed to save results to database %s: %w", config.DBPath, err)
		}
	}

	return rep, nil
}

func parseFile(filename string) (*ParsedFile, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	return &ParsedFile{Path: filename, File: file, Fset: fset}, nil
}

func writeAST(path string, fset *token.FileSet, file *ast.File) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	return printer.Fprint(f, fset, file)
}

func createOverlayFile(overlayPath string, overlays map[string]string) (err error) {
	type ov struct{ Replace map[string]string }
	data, err := json.Marshal(ov{Replace: overlays})
	if err != nil {
		return err
	}
	f, err := os.Create(overlayPath)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	_, err = f.Write(data)
	return err
}

type goTestResult struct {
	events   []TestEvent
	cmdErr   error
	parseErr error
}

func newIsolatedCmd(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	configureProcessGroup(cmd)
	cmd.Cancel = func() error {
		return killProcessGroup(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func runGoTest(ctx context.Context, pkgDir, overlay, runFilter string) goTestResult {
	args := []string{"test", "-count=1", "--json", "--overlay", overlay}
	if runFilter != "" {
		args = append(args, "-run", runFilter)
	}
	args = append(args, ".")

	cmd := newIsolatedCmd(ctx, pkgDir, "go", args...)

	out, cmdErr := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return goTestResult{cmdErr: ctx.Err()}
	}
	if len(out) == 0 {
		return goTestResult{cmdErr: cmdErr}
	}
	events, parseErr := parseGoTestOutput(out)
	return goTestResult{
		events:   events,
		cmdErr:   cmdErr,
		parseErr: parseErr,
	}
}

// classifyGoTestOutcome determines mutant status from parsed go test -json events
// and the command/parse errors, ensuring Go 1.24+ JSON build-fail events and
// package-level failures (init panics / TestMain exits) are never misclassified as survived.
func classifyGoTestOutcome(events []TestEvent, cmdErr, parseErr error, timedOut bool) (status string, bFailures int, killedBy, executed []string) {
	if timedOut {
		return "killed (timeout)", 0, nil, nil
	}

	var testKilled, buildFailed, pkgFailed bool
	for _, e := range events {
		if e.Test != "" {
			executed = append(executed, e.Test)
		}
		switch e.Action {
		case "build-fail":
			buildFailed = true
		case "fail":
			if e.FailedBuild != "" {
				buildFailed = true
			} else if e.Test != "" {
				testKilled = true
				killedBy = append(killedBy, e.Test)
			} else {
				pkgFailed = true
			}
		}
	}

	if buildFailed {
		return "killed", 1, nil, executed
	}
	if testKilled {
		return "killed", 0, ExtractLeafTests(killedBy), executed
	}
	if parseErr != nil {
		return "killed", 1, nil, executed
	}
	if pkgFailed {
		return "killed", 0, nil, executed
	}
	if cmdErr != nil {
		return "killed", 1, nil, executed
	}
	return "survived", 0, nil, executed
}

func parseGoTestOutput(testOutput []byte) ([]TestEvent, error) {
	var tests []TestEvent
	decoder := json.NewDecoder(bytes.NewReader(testOutput))
	for {
		var event TestEvent
		if err := decoder.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			return tests, fmt.Errorf("error decoding json event: %w", err)
		}
		tests = append(tests, event)
	}
	return tests, nil
}
