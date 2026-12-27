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
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const defaultCoverageTestTimeout = 30 * time.Second

// TestIndex provides thread-safe in-memory mapping from (file, line) to covering test names.
type TestIndex interface {
	GetCoveringTests(file string, line int) []string
	AddCoverage(file string, startLine, endLine int, testName string)
	IsCovered(file string, line int) bool
}

type coverageRange struct {
	startLine int
	endLine   int
	testName  string
}

// PackageTest identifies a test or subtest within a specific Go package import path.
type PackageTest struct {
	Package  string
	TestName string
}

// MemoryTestIndex is an in-memory thread-safe implementation of TestIndex.
type MemoryTestIndex struct {
	mu         sync.RWMutex
	ranges     map[string][]coverageRange // keyed by normalized file path
	discovered map[PackageTest]bool       // all tests and subtests observed during profiling
}

// NewMemoryTestIndex creates a new in-memory test coverage index.
func NewMemoryTestIndex() *MemoryTestIndex {
	return &MemoryTestIndex{
		ranges:     make(map[string][]coverageRange),
		discovered: make(map[PackageTest]bool),
	}
}

// AddDiscoveredTest records a test or subtest name discovered in pkg during profiling.
func (idx *MemoryTestIndex) AddDiscoveredTest(pkg, testName string) {
	pkg = strings.TrimSpace(pkg)
	testName = strings.TrimSpace(testName)
	if testName == "" {
		return
	}
	idx.mu.Lock()
	idx.discovered[PackageTest{Package: pkg, TestName: testName}] = true
	idx.mu.Unlock()
}

// DiscoveredTests returns all (package, test_name) pairs recorded during coverage profiling.
func (idx *MemoryTestIndex) DiscoveredTests() []PackageTest {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]PackageTest, 0, len(idx.discovered))
	for pt := range idx.discovered {
		out = append(out, pt)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Package != out[j].Package {
			return out[i].Package < out[j].Package
		}
		return out[i].TestName < out[j].TestName
	})
	return out
}

// normalizePath cleans and standardizes file path for consistent matching.
func normalizePath(path string) string {
	clean := filepath.ToSlash(filepath.Clean(path))
	if filepath.IsAbs(path) {
		return clean
	}
	if _, err := os.Stat(path); err == nil {
		if abs, absErr := filepath.Abs(path); absErr == nil {
			return filepath.ToSlash(filepath.Clean(abs))
		}
	}
	return clean
}

// AddCoverage registers a test covering the specified line range in a file
// under a single canonical normalized path key so distinct packages sharing a
// basename stay isolated and relative files never create duplicate ambiguous keys.
func (idx *MemoryTestIndex) AddCoverage(file string, startLine, endLine int, testName string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	normFile := normalizePath(file)
	idx.ranges[normFile] = append(idx.ranges[normFile], coverageRange{
		startLine: startLine,
		endLine:   endLine,
		testName:  testName,
	})
}

// IsCovered reports whether at least one test covers the specified line in the file.
func (idx *MemoryTestIndex) IsCovered(file string, line int) bool {
	return len(idx.GetCoveringTests(file, line)) > 0
}

// GetCoveringTests returns all unique test and subtest names that cover the given line.
func (idx *MemoryTestIndex) GetCoveringTests(file string, line int) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	testSet := make(map[string]bool)
	normFile := normalizePath(file)

	var candidateRanges [][]coverageRange

	// 1. Prioritize exact canonical match first.
	if r, exists := idx.ranges[normFile]; exists {
		candidateRanges = append(candidateRanges, r)
	}

	// 2. Fallback to path-segment matching without cross-package basename collisions.
	if len(candidateRanges) == 0 {
		if !strings.Contains(normFile, "/") {
			// Single bare filename query: only match if unambiguously backed by a single indexed file.
			suffix := "/" + normFile
			var matchedKey string
			matchCount := 0
			for key := range idx.ranges {
				if key == normFile || strings.HasSuffix(key, suffix) {
					matchedKey = key
					matchCount++
				}
			}
			if matchCount == 1 {
				candidateRanges = append(candidateRanges, idx.ranges[matchedKey])
			}
		} else {
			for key, r := range idx.ranges {
				if matchCoveragePath(normFile, key) {
					candidateRanges = append(candidateRanges, r)
				}
			}
		}
	}

	for _, list := range candidateRanges {
		for _, r := range list {
			if line >= r.startLine && line <= r.endLine {
				tName := strings.TrimSpace(r.testName)
				if tName != "" {
					testSet[tName] = true
				}
			}
		}
	}

	tests := make([]string, 0, len(testSet))
	for t := range testSet {
		tests = append(tests, t)
	}
	sort.Strings(tests)
	return tests
}

// BuildRunFilter generates the -run regex for go test matching exact tests and subtests.
// Correctly handles Go's hierarchical slash-splitting in testing/match.go.
func BuildRunFilter(tests []string) string {
	if len(tests) == 0 {
		return ""
	}

	// Deduplicate
	seen := make(map[string]bool)
	var unique []string
	for _, t := range tests {
		t = strings.TrimSpace(t)
		if t != "" && !seen[t] {
			seen[t] = true
			unique = append(unique, t)
		}
	}

	if len(unique) == 0 {
		return ""
	}
	if len(unique) == 1 {
		return "^" + regexp.QuoteMeta(unique[0]) + "$"
	}

	// Group tests by top-level parent function
	parentMap := make(map[string][]string)
	for _, t := range unique {
		if parent, sub, ok := strings.Cut(t, "/"); ok && parent != "" && sub != "" {
			parentMap[parent] = append(parentMap[parent], sub)
		} else {
			parentMap[t] = append(parentMap[t], "")
		}
	}

	// Case A: All subtests share the EXACT same parent test function
	if len(parentMap) == 1 {
		for parent, subs := range parentMap {
			hasEmpty := slices.Contains(subs, "")
			if hasEmpty || len(subs) == 0 {
				return "^" + regexp.QuoteMeta(parent) + "$"
			}
			quotedSubs := make([]string, len(subs))
			for i, s := range subs {
				quotedSubs[i] = regexp.QuoteMeta(s)
			}
			sort.Strings(quotedSubs)
			return "^" + regexp.QuoteMeta(parent) + "/(" + strings.Join(quotedSubs, "|") + ")$"
		}
	}

	// Case B: Tests span multiple parent functions
	var parents []string
	for parent := range parentMap {
		parents = append(parents, regexp.QuoteMeta(parent))
	}
	sort.Strings(parents)
	return "^(" + strings.Join(parents, "|") + ")$"
}

// BuildCoverageIndex profiles tests across the specified targets to map which tests cover which source lines.
// It compiles each target package's test binary once, runs individual tests with per-test timeout and process-group
// isolation (defaulting to 30s when perTestTimeout <= 0), and removes each package test binary immediately after execution.
func BuildCoverageIndex(ctx context.Context, targets []PackageTarget, workers int, tempDir string, perTestTimeout time.Duration) (*MemoryTestIndex, error) {
	index := NewMemoryTestIndex()
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if perTestTimeout <= 0 {
		perTestTimeout = defaultCoverageTestTimeout
	}

	for targetIdx, target := range targets {
		if err := profileTargetPackage(ctx, targetIdx, target, targets, workers, tempDir, perTestTimeout, index); err != nil {
			return nil, err
		}
	}

	return index, nil
}

func profileTargetPackage(ctx context.Context, targetIdx int, target PackageTarget, allTargets []PackageTarget, workers int, tempDir string, perTestTimeout time.Duration, index *MemoryTestIndex) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	tests, err := DiscoverTests(target.Dir)
	if err != nil || len(tests) == 0 {
		return nil
	}
	for _, t := range tests {
		index.AddDiscoveredTest(target.ImportPath, t)
	}

	testBin := filepath.Join(tempDir, fmt.Sprintf("test_pkg_%d.bin", targetIdx))
	if runtime.GOOS == "windows" {
		testBin += ".exe"
	}

	// Compile test binary with coverage enabled
	buildCmd := newIsolatedCmd(ctx, target.Dir, "go", "test", "-c", "-coverpkg=./...", "-o", testBin, ".")
	if _, err := buildCmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Fall back to -cover if -coverpkg=./... fails
		fallbackCmd := newIsolatedCmd(ctx, target.Dir, "go", "test", "-c", "-cover", "-o", testBin, ".")
		if out2, err2 := fallbackCmd.CombinedOutput(); err2 != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("failed to compile tests in %s: %s\n%s", target.Dir, err2, out2)
		}
	}
	defer func() { _ = os.Remove(testBin) }()

	type testJob struct {
		testName string
		index    int
	}
	jobChan := make(chan testJob, len(tests))
	for i, t := range tests {
		jobChan <- testJob{testName: t, index: i}
	}
	close(jobChan)

	numWorkers := min(workers, len(tests))
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	for range numWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobChan {
				if ctx.Err() != nil {
					return
				}

				covFile := filepath.Join(tempDir, fmt.Sprintf("cov_%d_%d.out", targetIdx, job.index))
				testCtx, testCancel := context.WithTimeout(ctx, perTestTimeout)
				runCmd := newIsolatedCmd(testCtx, target.Dir, testBin, "-test.v", "-test.run", "^"+regexp.QuoteMeta(job.testName)+"$", "-test.coverprofile="+covFile)
				out, err := runCmd.CombinedOutput()
				timedOut := testCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
				testCancel()
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						if timedOut {
							firstErr = fmt.Errorf("baseline test %q timed out after %v in %s", job.testName, perTestTimeout, target.Dir)
						} else {
							firstErr = fmt.Errorf("baseline test %q failed in %s: %s\n%s", job.testName, target.Dir, err, out)
						}
					}
					errMu.Unlock()
					_ = os.Remove(covFile)
					return
				}

				for line := range strings.SplitSeq(string(out), "\n") {
					line = strings.TrimSpace(line)
					if after, ok := strings.CutPrefix(line, "=== RUN"); ok {
						subName := strings.TrimSpace(after)
						if subName != "" {
							index.AddDiscoveredTest(target.ImportPath, subName)
						}
					}
				}

				if err := indexCoverageFile(index, covFile, job.testName, target.Dir, allTargets); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()

	return firstErr
}

// resolveCoverageFilePath maps a Go coverprofile import-qualified file path
// (e.g. "example.com/mod/pkgA/main.go") to its exact absolute path on disk when
// the package is in targets, avoiding cross-package collisions.
func resolveCoverageFilePath(covFile string, targets []PackageTarget) string {
	slashCov := filepath.ToSlash(filepath.Clean(covFile))
	// Prefer the longest matching ImportPath prefix so nested subpackages match accurately.
	bestLen := -1
	resolved := slashCov
	for _, tgt := range targets {
		if tgt.ImportPath == "" || tgt.Dir == "" {
			continue
		}
		prefix := tgt.ImportPath + "/"
		if strings.HasPrefix(slashCov, prefix) && len(tgt.ImportPath) > bestLen {
			rel := strings.TrimPrefix(slashCov, prefix)
			if rel != "" && !strings.Contains(rel, "/") {
				bestLen = len(tgt.ImportPath)
				resolved = filepath.ToSlash(filepath.Join(tgt.Dir, rel))
			}
		}
	}
	return resolved
}

func indexCoverageFile(index *MemoryTestIndex, covFile, testName, pkgDir string, targets []PackageTarget) error {
	cov, err := LoadCoverage(covFile)
	_ = os.Remove(covFile)
	if err != nil {
		return fmt.Errorf("failed to load coverage profile for test %q in %s: %w", testName, pkgDir, err)
	}
	for file, blocks := range cov.Blocks {
		resolvedFile := resolveCoverageFilePath(file, targets)
		for _, b := range blocks {
			index.AddCoverage(resolvedFile, b.StartLine, b.EndLine, testName)
		}
	}
	return nil
}
