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
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

// helper to assert mutation
func assertMutation(t *testing.T, m Mutator, src, expected string) {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	var mutations []Mutation
	ast.Inspect(file, func(n ast.Node) bool {
		mutations = append(mutations, m.Check(n)...)
		return true
	})

	if len(mutations) != 1 {
		t.Fatalf("expected 1 mutation, got %d", len(mutations))
	}

	// Normalize expected source
	fsetExpected := token.NewFileSet()
	fileExpected, err := parser.ParseFile(fsetExpected, "", expected, 0)
	if err != nil {
		t.Fatalf("invalid expected source: %s", err)
	}
	var bufExpected strings.Builder
	if err := printer.Fprint(&bufExpected, fsetExpected, fileExpected); err != nil {
		t.Fatal(err)
	}
	normalizedExpected := bufExpected.String()

	mut := mutations[0]
	mut.Apply()

	var buf strings.Builder
	if err := printer.Fprint(&buf, fset, file); err != nil {
		t.Fatal(err)
	}

	if got := buf.String(); got != normalizedExpected {
		t.Errorf("expected:\n%s\ngot:\n%s", normalizedExpected, got)
	}

	mut.Revert()
	buf.Reset()
	if err := printer.Fprint(&buf, fset, file); err != nil {
		t.Fatal(err)
	}

	// Normalize original source for revert check
	var bufSrc strings.Builder
	// Re-parse original src to normalize it
	fileSrc, _ := parser.ParseFile(fset, "", src, 0)
	if err := printer.Fprint(&bufSrc, fset, fileSrc); err != nil {
		t.Fatal(err)
	}
	normalizedSrc := bufSrc.String()

	if got := buf.String(); got != normalizedSrc {
		t.Errorf("revert failed. expected:\n%s\ngot:\n%s", normalizedSrc, got)
	}
}

func TestArithmeticMutator(t *testing.T) {
	m := &ArithmeticMutator{}
	if m.Name() != "ArithmeticMutator" {
		t.Errorf("expected ArithmeticMutator, got %s", m.Name())
	}

	tests := []struct {
		name     string
		src      string
		expected string
		none     bool
	}{
		{
			name: "Add to Sub",
			src: `package main

func main() { x := 1 + 2 }
`,
			expected: `package main

func main() { x := 1 - 2 }
`,
		},
		{
			name: "Sub to Add",
			src: `package main

func main() { x := 1 - 2 }
`,
			expected: `package main

func main() { x := 1 + 2 }
`,
		},
		{
			name: "Mul to Quo",
			src: `package main

func main() { x := 1 * 2 }
`,
			expected: `package main

func main() { x := 1 / 2 }
`,
		},
		{
			name: "Quo to Mul",
			src: `package main

func main() { x := 1 / 2 }
`,
			expected: `package main

func main() { x := 1 * 2 }
`,
		},
		{
			name: "Ignored Bitwise",
			src: `package main

func main() { x := 1 << 2 }
`,
			none: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.none {
				fset := token.NewFileSet()
				file, _ := parser.ParseFile(fset, "", tt.src, 0)
				var mutations []Mutation
				ast.Inspect(file, func(n ast.Node) bool {
					mutations = append(mutations, m.Check(n)...)
					return true
				})
				if len(mutations) != 0 {
					t.Errorf("expected 0 mutations, got %d", len(mutations))
				}
				return
			}
			assertMutation(t, m, tt.src, tt.expected)
		})
	}
}

func TestComparisonMutator(t *testing.T) {
	m := &ComparisonMutator{}
	if m.Name() != "ComparisonMutator" {
		t.Errorf("expected ComparisonMutator, got %s", m.Name())
	}

	tests := []struct {
		name     string
		src      string
		expected string
		none     bool
	}{
		{
			name: "EQL to NEQ",
			src: `package main

func main() { if x == y {} }
`,
			expected: `package main

func main() { if x != y {} }
`,
		},
		{
			name: "LSS to GEQ",
			src: `package main

func main() { if x < y {} }
`,
			expected: `package main

func main() { if x >= y {} }
`,
		},
		{
			name: "NEQ to EQL",
			src: `package main

func main() { if x != y {} }
`,
			expected: `package main

func main() { if x == y {} }
`,
		},
		{
			name: "GTR to LEQ",
			src: `package main

func main() { if x > y {} }
`,
			expected: `package main

func main() { if x <= y {} }
`,
		},
		{
			name: "LEQ to GTR",
			src: `package main

func main() { if x <= y {} }
`,
			expected: `package main

func main() { if x > y {} }
`,
		},
		{
			name: "GEQ to LSS",
			src: `package main

func main() { if x >= y {} }
`,
			expected: `package main

func main() { if x < y {} }
`,
		},
		{
			name: "Ignored Arithmetic",
			src: `package main
func main() { x := 1 + 2 }`,
			none: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.none {
				fset := token.NewFileSet()
				file, _ := parser.ParseFile(fset, "", tt.src, 0)
				var mutations []Mutation
				ast.Inspect(file, func(n ast.Node) bool {
					mutations = append(mutations, m.Check(n)...)
					return true
				})
				if len(mutations) != 0 {
					t.Errorf("expected 0 mutations, got %d", len(mutations))
				}
				return
			}
			assertMutation(t, m, tt.src, tt.expected)
		})
	}
}

func TestBooleanMutator(t *testing.T) {
	m := &BooleanMutator{}
	if m.Name() != "BooleanMutator" {
		t.Errorf("expected BooleanMutator, got %s", m.Name())
	}

	tests := []struct {
		name     string
		src      string
		expected string
		none     bool
	}{
		{
			name: "LAND to LOR",
			src: `package main

func main() { if x && y {} }
`,
			expected: `package main

func main() { if x || y {} }
`,
		},
		{
			name: "LOR to LAND",
			src: `package main

func main() { if x || y {} }
`,
			expected: `package main

func main() { if x && y {} }
`,
		},
		{
			name: "Ignored XOR",
			src: `package main
func main() { x := true ^ false }`,
			none: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.none {
				fset := token.NewFileSet()
				file, _ := parser.ParseFile(fset, "", tt.src, 0)
				var mutations []Mutation
				ast.Inspect(file, func(n ast.Node) bool {
					mutations = append(mutations, m.Check(n)...)
					return true
				})
				if len(mutations) != 0 {
					t.Errorf("expected 0 mutations, got %d", len(mutations))
				}
				return
			}
			assertMutation(t, m, tt.src, tt.expected)
		})
	}
}

func TestChainedBinaryExpressions_DistinctOpPos(t *testing.T) {
	src := `package main

func check(a, b, c bool, x, y, z int) bool {
	if a && b && c {
		return (x + y + z) > 0
	}
	return false
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "chained.go", src, 0)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}

	boolMut := &BooleanMutator{}
	arithMut := &ArithmeticMutator{}

	var boolMuts, arithMuts []Mutation
	ast.Inspect(file, func(n ast.Node) bool {
		boolMuts = append(boolMuts, boolMut.Check(n)...)
		arithMuts = append(arithMuts, arithMut.Check(n)...)
		return true
	})

	if len(boolMuts) != 2 {
		t.Fatalf("expected 2 boolean mutations for 'a && b && c', got %d", len(boolMuts))
	}
	if boolMuts[0].Pos == boolMuts[1].Pos {
		t.Errorf("chained boolean mutations share identical Pos (%d); expected distinct OpPos", boolMuts[0].Pos)
	}
	if boolMuts[0].ID == boolMuts[1].ID {
		t.Errorf("chained boolean mutations share identical ID (%q); expected distinct IDs", boolMuts[0].ID)
	}
	col0 := fset.Position(boolMuts[0].Pos).Column
	col1 := fset.Position(boolMuts[1].Pos).Column
	if col0 == col1 {
		t.Errorf("chained boolean mutations share identical column (%d); expected distinct operator columns", col0)
	}

	if len(arithMuts) != 2 {
		t.Fatalf("expected 2 arithmetic mutations for 'x + y + z', got %d", len(arithMuts))
	}
	if arithMuts[0].Pos == arithMuts[1].Pos || arithMuts[0].ID == arithMuts[1].ID {
		t.Errorf("chained arithmetic mutations collided: %+v vs %+v", arithMuts[0], arithMuts[1])
	}
}
