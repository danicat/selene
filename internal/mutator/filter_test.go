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

func TestBuildNonExecutableSet_SkipsImportsAndStructTagsOnly(t *testing.T) {
	src := `package sample

import (
	"fmt"
	str "strings"
	_ "io"
)

type Base struct {
	ID string ` + "`json:\"id\"`" + `
}

type Record struct {
	Base ` + "`json:\",inline\"`" + `
	Name string ` + "`json:\"name\" yaml:\"name\"`" + `
	Meta struct {
		Tag string ` + "`db:\"tag\"`" + `
	} ` + "`json:\"meta\"`" + `
}

var defaultPrefix = "selene"

func Format(r Record) string {
	inline := struct {
		Label string ` + "`json:\"label\"`" + `
	}{
		Label: "active",
	}
	return fmt.Sprintf("%s:%s:%s", defaultPrefix, str.TrimSpace(r.Name), inline.Label)
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "sample.go", src, 0)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}

	nonExec := BuildNonExecutableSet(file)
	m := &StringLiteralMutator{}

	rawCount := 0
	filteredCount := 0
	var keptLiterals []string

	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		muts := m.Check(n)
		rawCount += len(muts)
		if nonExec[n] {
			return true
		}
		filteredCount += len(muts)
		if len(muts) > 0 {
			if lit, ok := n.(*ast.BasicLit); ok {
				keptLiterals = append(keptLiterals, lit.Value)
			}
		}
		return true
	})

	// 3 import paths + 6 struct tags (ID, Base inline, Name, Meta.Tag, Meta, inline Label) = 9 non-executable literals
	// 3 executable string literals: "selene", "active", "%s:%s:%s"
	if rawCount != 12 {
		t.Fatalf("expected 12 raw string literal mutations (9 non-executable + 3 executable), got %d", rawCount)
	}
	if filteredCount != 3 {
		t.Fatalf("expected 3 filtered executable string literal mutations, got %d (kept: %v)", filteredCount, keptLiterals)
	}

	wantKept := []string{`"selene"`, `"active"`, `"%s:%s:%s"`}
	for i, want := range wantKept {
		if keptLiterals[i] != want {
			t.Errorf("keptLiterals[%d] = %s, want %s", i, keptLiterals[i], want)
		}
	}
}

func TestBuildNonExecutableSet_NilFile(t *testing.T) {
	if got := BuildNonExecutableSet(nil); len(got) != 0 {
		t.Errorf("expected empty map for nil file, got %d entries", len(got))
	}
}
