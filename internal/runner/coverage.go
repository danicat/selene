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
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Coverage represents code coverage data.
type Coverage struct {
	Blocks map[string][]Block
}

// Block represents a covered code block.
type Block struct {
	StartLine int
	StartCol  int
	EndLine   int
	EndCol    int
	Count     int
}

// LoadCoverage loads coverage data from a profile file.
func LoadCoverage(filename string) (*Coverage, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	cov := &Coverage{Blocks: make(map[string][]Block)}
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// Format: name.go:line.col,line.col numStmt count
		colonIdx := strings.LastIndex(line, ":")
		if colonIdx <= 0 {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): missing file separator", lineNum, line)
		}
		file := strings.TrimSpace(line[:colonIdx])
		rest := line[colonIdx+1:]
		if file == "" {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): empty file path", lineNum, line)
		}

		fields := strings.Fields(rest)
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): expected 3 fields, got %d", lineNum, line, len(fields))
		}

		rangeParts := strings.Split(fields[0], ",")
		if len(rangeParts) != 2 {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): expected start,end range", lineNum, line)
		}

		startParts := strings.Split(rangeParts[0], ".")
		endParts := strings.Split(rangeParts[1], ".")
		if len(startParts) != 2 || len(endParts) != 2 {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): expected line.col coordinates", lineNum, line)
		}

		startLine, err := strconv.Atoi(startParts[0])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid start line: %w", lineNum, line, err)
		}
		startCol, err := strconv.Atoi(startParts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid start col: %w", lineNum, line, err)
		}
		endLine, err := strconv.Atoi(endParts[0])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid end line: %w", lineNum, line, err)
		}
		endCol, err := strconv.Atoi(endParts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid end col: %w", lineNum, line, err)
		}
		numStmt, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid statement count: %w", lineNum, line, err)
		}
		count, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): invalid execution count: %w", lineNum, line, err)
		}
		if startLine <= 0 || startCol <= 0 || endLine <= 0 || endCol <= 0 || endLine < startLine || numStmt < 0 || count < 0 {
			return nil, fmt.Errorf("invalid coverage profile line %d (%q): out-of-range coordinates or counts", lineNum, line)
		}

		if count > 0 {
			cov.Blocks[file] = append(cov.Blocks[file], Block{
				StartLine: startLine,
				StartCol:  startCol,
				EndLine:   endLine,
				EndCol:    endCol,
				Count:     count,
			})
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return cov, nil
}

// IsCovered checks if a position is covered.
// Note: filename in coverage profile might be relative or absolute depending on how test was run.
// We assume simple matching for now.
func (c *Coverage) IsCovered(filename string, line int) bool {
	// Try to match filename suffix
	for covFile, blocks := range c.Blocks {
		match := false
		if strings.HasSuffix(filename, covFile) {
			match = true
		} else if strings.HasSuffix(covFile, filepath.Base(filename)) {
			// If coverage file ends with our filename (e.g. pkg/file.go ends with file.go)
			// This is useful when comparing absolute paths to relative ones in profile.
			match = true
		} else {

			// If covFile has a module prefix, try to match after the last / of the module name
			// This is still a bit simplified but better than before.
			// Actually, the most robust way is to see if the filename ends with the covFile
			// after we possibly strip some components.
			// Let's try matching the components from right to left.
			fParts := strings.Split(filename, "/")
			cParts := strings.Split(covFile, "/")

			if len(fParts) > 0 && len(cParts) > 0 {
				i := len(fParts) - 1
				j := len(cParts) - 1
				for i >= 0 && j >= 0 && fParts[i] == cParts[j] {
					i--
					j--
				}
				// If we matched at least the filename and the immediate parent dir
				if (len(cParts)-1-j) >= 2 || (len(cParts) == 1 && j == -1) {
					match = true
				}
			}
		}

		if match {
			for _, b := range blocks {
				if line >= b.StartLine && line <= b.EndLine {
					return true
				}
			}
		}
	}
	return false
}
