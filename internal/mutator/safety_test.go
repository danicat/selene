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

package mutator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestBuildDestructiveExclusionSet_DestructiveCallArguments(t *testing.T) {
	src := `package test
import "os"
import "os/exec"

func Cleanup(dir string) {
	os.RemoveAll(dir + "/cache")
	exec.Command("rm", "-rf", dir)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "cleanup.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	exclusions := BuildDestructiveExclusionSet(file, fset)
	if len(exclusions) == 0 {
		t.Fatalf("expected non-empty exclusion set for destructive calls")
	}

	stringMut := &StringLiteralMutator{}
	var mutCount int
	var excludedMutCount int
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		muts := stringMut.Check(n)
		for range muts {
			mutCount++
			if reason, ok := exclusions[n]; ok {
				excludedMutCount++
				t.Logf("Found excluded string mut: %s", reason)
			}
		}
		return true
	})

	if mutCount == 0 {
		t.Fatalf("expected string mutations in cleanup.go")
	}
	if excludedMutCount == 0 {
		t.Fatalf("expected string mutations inside os.RemoveAll/exec.Command to be excluded")
	}
}

func TestBuildDestructiveExclusionSet_Guards(t *testing.T) {
	src := `package test
import "os"

func SafeDelete(path string) {
	if path != "/" && path != "" {
		os.Remove(path)
	}
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "safedelete.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	exclusions := BuildDestructiveExclusionSet(file, fset)
	compMut := &ComparisonMutator{}

	var compMutsCount int
	var excludedCompMutsCount int
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		muts := compMut.Check(n)
		for range muts {
			compMutsCount++
			if reason, ok := exclusions[n]; ok {
				excludedCompMutsCount++
				t.Logf("Found excluded comparison guard: %s", reason)
			}
		}
		return true
	})

	if compMutsCount == 0 {
		t.Fatalf("expected comparison mutations on 'path != \"/\"'")
	}
	if excludedCompMutsCount == 0 {
		t.Fatalf("expected comparison mutations guarding os.Remove to be excluded")
	}
}

func TestBuildDestructiveExclusionSet_AliasedImportsAndWriteSinks(t *testing.T) {
	src := `package test

import (
	o "os"
	osexec "os/exec"
	sys "syscall"
)

func Apply(dir, src, dst string) error {
	_ = o.WriteFile(dst, []byte("payload"), 0o600)
	_, _ = o.Create(dir + "/new.txt")
	_ = o.Rename(src, dst)
	_ = o.Symlink(src, dst)
	_, _ = o.OpenFile(dst, o.O_CREATE|o.O_WRONLY, 0o600)
	_ = osexec.Command("sh", "-c", "echo hi")
	_ = sys.Unlink(dst)
	return nil
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "aliased.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	aliases := buildImportAliasMap(file)
	if aliases["o"] != "os" || aliases["osexec"] != "os/exec" || aliases["sys"] != "syscall" {
		t.Fatalf("unexpected alias map: %+v", aliases)
	}

	exclusions := BuildDestructiveExclusionSet(file, fset)
	expectedSinks := map[string]bool{
		"os.WriteFile":   false,
		"os.Create":      false,
		"os.Rename":      false,
		"os.Symlink":     false,
		"os.OpenFile":    false,
		"exec.Command":   false,
		"syscall.Unlink": false,
	}

	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if isDest, sink := isDestructiveCall(call, aliases); isDest {
				if _, tracked := expectedSinks[sink]; tracked {
					expectedSinks[sink] = true
				}
				for _, arg := range call.Args {
					if _, excluded := exclusions[arg]; !excluded {
						t.Errorf("expected argument to aliased sink %s to be excluded", sink)
					}
				}
			}
		}
		return true
	})

	for sink, seen := range expectedSinks {
		if !seen {
			t.Errorf("expected aliased sink %s to be detected", sink)
		}
	}
}

func TestBuildDestructiveExclusionSet_EarlyReturnSiblingGuard(t *testing.T) {
	src := `package test

import (
	"errors"
	o "os"
)

func Purge(dir string, verbose bool) error {
	if verbose {
		_ = "logging"
	}
	if dir == "/" || dir == "" {
		return errors.New("refusing unsafe path")
	}
	return o.RemoveAll(dir)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "early_guard.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	exclusions := BuildDestructiveExclusionSet(file, fset)
	compMut := &ComparisonMutator{}

	var compTotal, compExcluded int
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		for range compMut.Check(n) {
			compTotal++
			if reason, ok := exclusions[n]; ok && reason == "early-return guard for os.RemoveAll" {
				compExcluded++
			}
		}
		return true
	})

	if compTotal != 2 {
		t.Fatalf("expected 2 comparison mutations in early-return guard, got %d", compTotal)
	}
	if compExcluded != 2 {
		t.Fatalf("expected both comparison mutations in early-return guard to be excluded, got %d", compExcluded)
	}

	// Non-terminating `if verbose` block before the guard must NOT be excluded.
	ast.Inspect(file, func(n ast.Node) bool {
		if ifStmt, ok := n.(*ast.IfStmt); ok {
			if id, ok := ifStmt.Cond.(*ast.Ident); ok && id.Name == "verbose" {
				if reason, excluded := exclusions[id]; excluded {
					t.Errorf("non-terminating if condition 'verbose' should not be excluded, got reason %q", reason)
				}
			}
		}
		return true
	})
}

func TestBuildDestructiveExclusionSet_IgnoresNonStdlibShadowPackage(t *testing.T) {
	src := `package test

import os "example.com/custom/os"

func Touch(p string) {
	os.RemoveAll(p)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "shadow.go", src, 0)
	if err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	if exclusions := BuildDestructiveExclusionSet(file, fset); len(exclusions) != 0 {
		t.Errorf("expected zero exclusions for non-stdlib package shadowing 'os', got %d", len(exclusions))
	}
}
