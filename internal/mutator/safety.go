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
	"path"
	"strconv"
)

// destructiveSinks maps standard library import paths to function names that
// perform destructive or filesystem-mutating operations.
var destructiveSinks = map[string]map[string]bool{
	"os": {
		"RemoveAll": true,
		"Remove":    true,
		"Truncate":  true,
		"Chmod":     true,
		"Chown":     true,
		"Exit":      true,
		"WriteFile": true,
		"Create":    true,
		"Rename":    true,
		"Symlink":   true,
		"OpenFile":  true,
	},
	"os/exec": {
		"Command":        true,
		"CommandContext": true,
	},
	"syscall": {
		"Unlink": true,
		"Rmdir":  true,
		"Kill":   true,
		"Exec":   true,
	},
}

// buildImportAliasMap resolves local package identifiers (including explicit
// import aliases such as `o "os"` or `osexec "os/exec"`) to their stdlib import path.
func buildImportAliasMap(file *ast.File) map[string]string {
	aliases := make(map[string]string)
	for _, imp := range file.Imports {
		if imp == nil || imp.Path == nil {
			continue
		}
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if _, ok := destructiveSinks[importPath]; !ok {
			continue
		}
		localName := path.Base(importPath)
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			localName = imp.Name.Name
		}
		aliases[localName] = importPath
	}
	return aliases
}

func isDestructiveCall(call *ast.CallExpr, aliases map[string]string) (bool, string) {
	if call == nil {
		return false, ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false, ""
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return false, ""
	}

	importPath, exists := aliases[ident.Name]
	if !exists {
		return false, ""
	}
	if destructiveSinks[importPath][sel.Sel.Name] {
		return true, fmt.Sprintf("%s.%s", path.Base(importPath), sel.Sel.Name)
	}
	return false, ""
}

func containsDestructiveCall(n ast.Node, aliases map[string]string) (bool, string) {
	if n == nil {
		return false, ""
	}
	var found bool
	var sinkName string

	ast.Inspect(n, func(node ast.Node) bool {
		if found {
			return false
		}
		if call, ok := node.(*ast.CallExpr); ok {
			if isDest, name := isDestructiveCall(call, aliases); isDest {
				found = true
				sinkName = name
				return false
			}
		}
		return true
	})

	return found, sinkName
}

// blockTerminates reports whether block ends with a control-flow exit
// (return, branch, panic, or os.Exit), making a wrapping if-condition an
// early-return guard for subsequent sibling statements.
func blockTerminates(block *ast.BlockStmt, aliases map[string]string) bool {
	if block == nil || len(block.List) == 0 {
		return false
	}
	switch stmt := block.List[len(block.List)-1].(type) {
	case *ast.ReturnStmt, *ast.BranchStmt:
		return true
	case *ast.ExprStmt:
		call, ok := stmt.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "panic" {
			return true
		}
		if isDest, sink := isDestructiveCall(call, aliases); isDest && sink == "os.Exit" {
			return true
		}
	}
	return false
}

// BuildDestructiveExclusionSet scans an AST file and returns all AST nodes
// that are arguments or safety guards (wrapping if/else or early-return sibling
// guards) protecting destructive stdlib calls, resolving Go import aliases accurately.
func BuildDestructiveExclusionSet(file *ast.File, _ *token.FileSet) map[ast.Node]string {
	exclusions := make(map[ast.Node]string)
	if file == nil {
		return exclusions
	}

	aliases := buildImportAliasMap(file)
	if len(aliases) == 0 {
		return exclusions
	}

	inspectStmtList := func(stmts []ast.Stmt) {
		var trailingSink string
		for i := len(stmts) - 1; i >= 0; i-- {
			if ifStmt, ok := stmts[i].(*ast.IfStmt); ok && trailingSink != "" && blockTerminates(ifStmt.Body, aliases) {
				markNodeAndChildren(ifStmt.Cond, fmt.Sprintf("early-return guard for %s", trailingSink), exclusions)
			}
			if containsDest, sink := containsDestructiveCall(stmts[i], aliases); containsDest {
				trailingSink = sink
			}
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if isDest, sink := isDestructiveCall(node, aliases); isDest {
				reason := fmt.Sprintf("argument to %s", sink)
				for _, arg := range node.Args {
					markNodeAndChildren(arg, reason, exclusions)
				}
			}
		case *ast.IfStmt:
			if containsDest, sink := containsDestructiveCall(node.Body, aliases); containsDest {
				markNodeAndChildren(node.Cond, fmt.Sprintf("guard for %s in if-block", sink), exclusions)
			}
			if node.Else != nil {
				if containsDest, sink := containsDestructiveCall(node.Else, aliases); containsDest {
					markNodeAndChildren(node.Cond, fmt.Sprintf("guard for %s in else-block", sink), exclusions)
				}
			}
		case *ast.BlockStmt:
			inspectStmtList(node.List)
		case *ast.CaseClause:
			inspectStmtList(node.Body)
		case *ast.CommClause:
			inspectStmtList(node.Body)
		}
		return true
	})

	return exclusions
}

func markNodeAndChildren(root ast.Node, reason string, set map[ast.Node]string) {
	if root == nil {
		return
	}
	ast.Inspect(root, func(n ast.Node) bool {
		if n != nil {
			set[n] = reason
		}
		return true
	})
}
