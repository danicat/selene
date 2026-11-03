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
	"fmt"
	"go/ast"
	"go/token"
)

// ReverseIfCond negates the condition of an if statement.
type ReverseIfCond struct{}

func (m *ReverseIfCond) Name() string {
	return "ReverseIfCond"
}

func (m *ReverseIfCond) Check(n ast.Node) []Mutation {
	stmt, ok := n.(*ast.IfStmt)
	if !ok {
		return nil
	}

	// Capture the original condition
	originalCond := stmt.Cond

	// Define the mutated condition
	var mutatedCond ast.Expr
	if unary, ok := stmt.Cond.(*ast.UnaryExpr); ok && unary.Op == token.NOT {
		mutatedCond = unary.X
	} else {
		mutatedCond = &ast.UnaryExpr{
			Op: token.NOT,
			X:  &ast.ParenExpr{X: stmt.Cond},
		}
	}

	return []Mutation{
		{
			ID:  fmt.Sprintf("ReverseIfCond_%d", stmt.Pos()),
			Pos: stmt.Pos(),
			Apply: func() {
				stmt.Cond = mutatedCond
			},
			Revert: func() {
				stmt.Cond = originalCond
			},
		},
	}
}
