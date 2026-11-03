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

// ConditionalsBoundaryMutator relaxes or tightens boundary checks (< ↔ <=, > ↔ >=).
type ConditionalsBoundaryMutator struct{}

func (m *ConditionalsBoundaryMutator) Name() string {
	return "ConditionalsBoundaryMutator"
}

func (m *ConditionalsBoundaryMutator) Check(n ast.Node) []Mutation {
	expr, ok := n.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	var newOp token.Token
	switch expr.Op {
	case token.LSS: // <
		newOp = token.LEQ // <=
	case token.LEQ: // <=
		newOp = token.LSS // <
	case token.GTR: // >
		newOp = token.GEQ // >=
	case token.GEQ: // >=
		newOp = token.GTR // >
	default:
		return nil
	}

	originalOp := expr.Op

	return []Mutation{
		{
			ID:  fmt.Sprintf("ConditionalsBoundary_%d", expr.OpPos),
			Pos: expr.OpPos,
			Apply: func() {
				expr.Op = newOp
			},
			Revert: func() {
				expr.Op = originalOp
			},
		},
	}
}

// IncrementDecrementMutator swaps ++ and --.
type IncrementDecrementMutator struct{}

func (m *IncrementDecrementMutator) Name() string {
	return "IncrementDecrementMutator"
}

func (m *IncrementDecrementMutator) Check(n ast.Node) []Mutation {
	stmt, ok := n.(*ast.IncDecStmt)
	if !ok {
		return nil
	}

	var newTok token.Token
	switch stmt.Tok {
	case token.INC:
		newTok = token.DEC
	case token.DEC:
		newTok = token.INC
	default:
		return nil
	}

	originalTok := stmt.Tok

	return []Mutation{
		{
			ID:  fmt.Sprintf("IncrementDecrement_%d", stmt.TokPos),
			Pos: stmt.TokPos,
			Apply: func() {
				stmt.Tok = newTok
			},
			Revert: func() {
				stmt.Tok = originalTok
			},
		},
	}
}
