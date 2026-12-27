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

import "go/ast"

// BuildNonExecutableSet returns AST nodes that carry non-executable metadata—
// specifically import path strings (*ast.ImportSpec.Path) and static struct
// field tags (*ast.Field.Tag inside *ast.StructType)—so mutation discovery
// skips them and excludes them from the mutation denominator.
func BuildNonExecutableSet(file *ast.File) map[ast.Node]bool {
	skipped := make(map[ast.Node]bool)
	if file == nil {
		return skipped
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ImportSpec:
			if node.Path != nil {
				skipped[node.Path] = true
			}
		case *ast.StructType:
			if node.Fields != nil {
				for _, field := range node.Fields.List {
					if field != nil && field.Tag != nil {
						skipped[field.Tag] = true
					}
				}
			}
		}
		return true
	})

	return skipped
}
