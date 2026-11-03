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
	"go/token"
)

// Mutation represents a single code mutation.
type Mutation struct {
	ID     string    // Unique identifier for the mutation
	Pos    token.Pos // Position in the source file
	Apply  func()    // Applies the mutation to the AST
	Revert func()    // Reverts the mutation
}

// Mutator defines the interface for code mutations.
type Mutator interface {
	// Name returns the name of the mutator.
	Name() string
	// Check checks a node for possible mutations and returns them.
	Check(n ast.Node) []Mutation
}
