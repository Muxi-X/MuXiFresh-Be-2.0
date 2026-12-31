package nacos

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// All 16 image binaries must exit before constructing any service in config
// check mode. Detect an accidentally omitted exit, moved flag or new startup
// entrypoint that bypasses this contract.
func TestEveryServiceEntrypointHasPreflightGuard(t *testing.T) {
	expected := map[string]bool{"form-api": true, "form-rpc": true, "gateway": true, "intro-api": true, "intro-rpc": true, "review": true, "schedule-api": true, "schedule-rpc": true, "task": true, "assignment": true, "comment": true, "submission": true, "user-api": true, "user-rpc": true, "user-auth": true, "accountCenter": true}
	got := map[string]bool{}
	isCall := func(expr ast.Expr, pkg, name string) bool {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return false
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		ident, ok := selector.X.(*ast.Ident)
		return ok && ident.Name == pkg && selector.Sel.Name == name
	}
	err := filepath.WalkDir(filepath.Join("..", "..", "app"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		if file.Name.Name != "main" {
			return nil
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "main" || fn.Body == nil {
				continue
			}
			hasServiceLoad := false
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				if expr, ok := node.(ast.Expr); ok && (isCall(expr, "nacos", "MustLoadService") || isCall(expr, "nacos", "MustLoadServiceForStart")) {
					hasServiceLoad = true
				}
				return true
			})
			if !hasServiceLoad {
				continue
			}
			stmts := fn.Body.List
			if len(stmts) < 4 {
				t.Errorf("%s: startup preflight guard missing", path)
				continue
			}
			assign, ok := stmts[0].(*ast.AssignStmt)
			if !ok || len(assign.Rhs) != 1 || !isCall(assign.Rhs[0], "nacos", "CheckConfigFlag") {
				t.Errorf("%s: preflight flag must be registered before flag.Parse", path)
				continue
			}
			parse, ok := stmts[1].(*ast.ExprStmt)
			if !ok || !isCall(parse.X, "flag", "Parse") {
				t.Errorf("%s: expected flag.Parse before load", path)
				continue
			}
			if _, ok := stmts[2].(*ast.DeclStmt); !ok {
				t.Errorf("%s: config declaration must precede preflight guard", path)
				continue
			}
			guard, ok := stmts[3].(*ast.IfStmt)
			if !ok || len(guard.Body.List) != 1 {
				t.Errorf("%s: preflight guard must precede service construction", path)
				continue
			}
			neg, ok := guard.Cond.(*ast.UnaryExpr)
			if !ok || neg.Op != token.NOT || !isCall(neg.X, "nacos", "MustLoadServiceForStart") {
				t.Errorf("%s: expected return when preflight requests exit", path)
				continue
			}
			if _, ok := guard.Body.List[0].(*ast.ReturnStmt); !ok {
				t.Errorf("%s: preflight guard must return immediately", path)
				continue
			}
			call := neg.X.(*ast.CallExpr)
			if len(call.Args) < 3 {
				t.Errorf("%s: missing service Data ID", path)
				continue
			}
			flagPointer, ok := call.Args[0].(*ast.StarExpr)
			if !ok || len(assign.Lhs) != 1 {
				t.Errorf("%s: preflight guard must dereference the registered flag", path)
				continue
			}
			flagIdent, ok := flagPointer.X.(*ast.Ident)
			registered, okRegistered := assign.Lhs[0].(*ast.Ident)
			if !ok || !okRegistered || flagIdent.Name != registered.Name {
				t.Errorf("%s: preflight guard must receive the registered flag", path)
				continue
			}
			idLiteral, ok := call.Args[1].(*ast.BasicLit)
			if !ok {
				t.Errorf("%s: nonliteral service Data ID", path)
				continue
			}
			id, err := strconv.Unquote(idLiteral.Value)
			if err != nil {
				return err
			}
			if !expected[id] || got[id] {
				t.Errorf("%s: unexpected or duplicate service Data ID %s", path, id)
			}
			got[id] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for id := range expected {
		if !got[id] {
			t.Errorf("missing startup preflight coverage for %s", id)
		}
	}
}
