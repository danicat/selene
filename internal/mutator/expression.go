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

// ArithmeticMutator mutates arithmetic operators (+, -, *, /).
type ArithmeticMutator struct{}

func (m *ArithmeticMutator) Name() string {
	return "ArithmeticMutator"
}

func (m *ArithmeticMutator) Check(n ast.Node) []Mutation {
	expr, ok := n.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	var newOp token.Token
	switch expr.Op {
	case token.ADD:
		newOp = token.SUB
	case token.SUB:
		newOp = token.ADD
	case token.MUL:
		newOp = token.QUO
	case token.QUO:
		newOp = token.MUL
	default:
		return nil
	}

	originalOp := expr.Op

	return []Mutation{
		{
			ID:  fmt.Sprintf("Arithmetic_%d", expr.OpPos),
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

// ComparisonMutator mutates comparison operators (==, !=, <, >, <=, >=).
type ComparisonMutator struct{}

func (m *ComparisonMutator) Name() string {
	return "ComparisonMutator"
}

func (m *ComparisonMutator) Check(n ast.Node) []Mutation {
	expr, ok := n.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	var newOp token.Token
	switch expr.Op {
	case token.EQL:
		newOp = token.NEQ
	case token.NEQ:
		newOp = token.EQL
	case token.LSS:
		newOp = token.GEQ
	case token.GTR:
		newOp = token.LEQ
	case token.LEQ:
		newOp = token.GTR
	case token.GEQ:
		newOp = token.LSS
	default:
		return nil
	}

	originalOp := expr.Op

	return []Mutation{
		{
			ID:  fmt.Sprintf("Comparison_%d", expr.OpPos),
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

// BooleanMutator mutates boolean operators (&&, ||).
type BooleanMutator struct{}

func (m *BooleanMutator) Name() string {
	return "BooleanMutator"
}

func (m *BooleanMutator) Check(n ast.Node) []Mutation {
	expr, ok := n.(*ast.BinaryExpr)
	if !ok {
		return nil
	}

	var newOp token.Token
	switch expr.Op {
	case token.LAND:
		newOp = token.LOR
	case token.LOR:
		newOp = token.LAND
	default:
		return nil
	}

	originalOp := expr.Op

	return []Mutation{
		{
			ID:  fmt.Sprintf("Boolean_%d", expr.OpPos),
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
