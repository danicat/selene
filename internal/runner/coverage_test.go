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
	"testing"
)

func TestLoadCoverage_ValidProfile(t *testing.T) {
	profile := `mode: set

example.com/pkg/calc.go:10.2,12.15 2 1
example.com/pkg/calc.go:14.2,16.5 1 0
C:\repo\pkg\win.go:20.1,25.4 3 2
`
	covPath := filepath.Join(t.TempDir(), "cover.out")
	if err := os.WriteFile(covPath, []byte(profile), 0o600); err != nil {
		t.Fatalf("failed to write profile: %v", err)
	}

	cov, err := LoadCoverage(covPath)
	if err != nil {
		t.Fatalf("LoadCoverage failed on valid profile: %v", err)
	}

	calcBlocks := cov.Blocks["example.com/pkg/calc.go"]
	if len(calcBlocks) != 1 {
		t.Fatalf("expected 1 covered block for calc.go (count==0 skipped), got %d (%+v)", len(calcBlocks), calcBlocks)
	}
	want := Block{StartLine: 10, StartCol: 2, EndLine: 12, EndCol: 15, Count: 1}
	if calcBlocks[0] != want {
		t.Errorf("calc.go block = %+v, want %+v", calcBlocks[0], want)
	}

	winBlocks := cov.Blocks[`C:\repo\pkg\win.go`]
	if len(winBlocks) != 1 {
		t.Fatalf("expected 1 covered block for Windows drive-letter path, got %d", len(winBlocks))
	}
	if winBlocks[0].StartLine != 20 || winBlocks[0].EndLine != 25 || winBlocks[0].Count != 2 {
		t.Errorf("unexpected Windows block: %+v", winBlocks[0])
	}
}

func TestLoadCoverage_RejectsMalformedLines(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{name: "missing colon separator", line: "foo.go 10.1,20.2 1 1"},
		{name: "empty file path", line: ":10.1,20.2 1 1"},
		{name: "too few fields", line: "foo.go:10.1,20.2 1"},
		{name: "too many fields", line: "foo.go:10.1,20.2 1 1 extra"},
		{name: "missing comma in range", line: "foo.go:10.1-20.2 1 1"},
		{name: "missing dot in start coord (no panic)", line: "foo.go:10,20.2 1 1"},
		{name: "missing dot in end coord (no panic)", line: "foo.go:10.1,20 1 1"},
		{name: "extra dot in start coord", line: "foo.go:10.1.2,20.2 1 1"},
		{name: "non-numeric start line", line: "foo.go:abc.1,20.2 1 1"},
		{name: "non-numeric start col", line: "foo.go:10.xyz,20.2 1 1"},
		{name: "non-numeric end line", line: "foo.go:10.1,def.2 1 1"},
		{name: "non-numeric end col", line: "foo.go:10.1,20.uvw 1 1"},
		{name: "non-numeric numStmt", line: "foo.go:10.1,20.2 bad 1"},
		{name: "non-numeric count", line: "foo.go:10.1,20.2 1 nope"},
		{name: "zero line coordinate", line: "foo.go:0.1,20.2 1 1"},
		{name: "negative line coordinate", line: "foo.go:-1.1,20.2 1 1"},
		{name: "inverted line range", line: "foo.go:25.1,20.2 1 1"},
		{name: "negative count", line: "foo.go:10.1,20.2 1 -1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			covPath := filepath.Join(t.TempDir(), "bad.out")
			content := "mode: set\n" + tc.line + "\n"
			if err := os.WriteFile(covPath, []byte(content), 0o600); err != nil {
				t.Fatalf("failed to write test profile: %v", err)
			}

			cov, err := LoadCoverage(covPath)
			if err == nil {
				t.Fatalf("expected error for malformed line %q, got cov=%+v", tc.line, cov)
			}
		})
	}

	t.Run("missing file returns error", func(t *testing.T) {
		if _, err := LoadCoverage(filepath.Join(t.TempDir(), "does-not-exist.out")); err == nil {
			t.Fatalf("expected error for missing coverage file")
		}
	})
}

func TestCoverage_IsCovered(t *testing.T) {
	cov := &Coverage{
		Blocks: map[string][]Block{
			"example.com/pkg/calc.go": {
				{StartLine: 10, StartCol: 1, EndLine: 15, EndCol: 2, Count: 1},
			},
		},
	}

	if !cov.IsCovered("/abs/workspace/pkg/calc.go", 12) {
		t.Errorf("expected line 12 to be covered")
	}
	if cov.IsCovered("/abs/workspace/pkg/calc.go", 20) {
		t.Errorf("expected line 20 not to be covered")
	}
	if cov.IsCovered("/abs/workspace/pkg/other.go", 12) {
		t.Errorf("expected other.go line 12 not to be covered")
	}
}

func TestCoverage_IsCovered_NoBasenameCollision(t *testing.T) {
	cov := &Coverage{
		Blocks: map[string][]Block{
			"example.com/mod/pkgA/main.go": {
				{StartLine: 5, StartCol: 1, EndLine: 10, EndCol: 2, Count: 1},
			},
		},
	}

	if !cov.IsCovered("/tmp/workspace/pkgA/main.go", 7) {
		t.Errorf("expected pkgA/main.go line 7 to be covered")
	}
	if cov.IsCovered("/tmp/workspace/pkgB/main.go", 7) {
		t.Errorf("pkgB/main.go line 7 must NOT collide with pkgA/main.go coverage")
	}
	if cov.IsCovered("main.go", 7) {
		t.Errorf("bare filename main.go must NOT match package-qualified pkgA/main.go coverage")
	}
}
