package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
)

func selectorName(expr ast.Expr) string {
	if s, ok := expr.(*ast.SelectorExpr); ok {
		return s.Sel.Name
	}
	return ""
}

func literalString(t *testing.T, expr ast.Expr) string {
	t.Helper()
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		t.Fatalf("expected string literal, got %T", expr)
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type routeInfo struct {
	withJWT bool
}

func registeredRoutes(t *testing.T, file string) map[string]routeInfo {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]routeInfo{}
	ast.Inspect(f, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || selectorName(call.Fun) != "AddRoutes" {
			return true
		}
		prefix := ""
		withJWT := false
		for _, arg := range call.Args[1:] {
			opt, ok := arg.(*ast.CallExpr)
			if !ok {
				continue
			}
			switch selectorName(opt.Fun) {
			case "WithPrefix":
				prefix = literalString(t, opt.Args[0])
			case "WithJwt":
				withJWT = true
			}
		}
		list, ok := call.Args[0].(*ast.CompositeLit)
		if !ok {
			t.Fatalf("%s: expected literal route list", fset.Position(call.Pos()))
		}
		for _, item := range list.Elts {
			itemLit, ok := item.(*ast.CompositeLit)
			if !ok {
				t.Fatalf("%s: expected literal route entry", fset.Position(item.Pos()))
			}
			var method, route string
			for _, field := range itemLit.Elts {
				kv, ok := field.(*ast.KeyValueExpr)
				if !ok {
					t.Fatalf("%s: expected key-value route field", fset.Position(field.Pos()))
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok {
					t.Fatalf("%s: expected identifier route field", fset.Position(kv.Key.Pos()))
				}
				switch key.Name {
				case "Method":
					if _, ok := kv.Value.(*ast.BasicLit); ok {
						method = literalString(t, kv.Value)
					} else {
						method = strings.ToUpper(strings.TrimPrefix(selectorName(kv.Value), "Method"))
					}
				case "Path":
					route = literalString(t, kv.Value)
				}
			}
			if method == "" || route == "" {
				t.Fatalf("%s: missing method or path", fset.Position(item.Pos()))
			}
			parts := strings.Split(path.Join("/", prefix, route), "/")
			for i, p := range parts {
				if name, ok := strings.CutPrefix(p, ":"); ok {
					parts[i] = "{" + name + "}"
				}
			}
			key := method + " " + strings.Join(parts, "/")
			if _, exists := routes[key]; exists {
				t.Fatalf("%s: duplicate route %s", fset.Position(item.Pos()), key)
			}
			routes[key] = routeInfo{withJWT: withJWT}
		}
		return false
	})
	if len(routes) == 0 {
		t.Fatal("no registered routes")
	}
	return routes
}

func explicitPublic(op json.RawMessage) (bool, error) {
	var body struct {
		Security json.RawMessage `json:"security"`
	}
	if err := json.Unmarshal(op, &body); err != nil {
		return false, err
	}
	return bytes.Equal(bytes.TrimSpace(body.Security), []byte("[]")), nil
}

func TestSwaggerRoutes(t *testing.T) {
	for _, name := range []string{"form", "review", "task", "user"} {
		t.Run(name, func(t *testing.T) {
			dir := "../../app/" + name + "/cmd/api/"
			if name == "form" {
				dir = "../../app/form/api/"
			}
			routes := registeredRoutes(t, dir+"internal/handler/routes.go")
			data, err := os.ReadFile(dir + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				BasePath string                                `json:"basePath"`
				Paths    map[string]map[string]json.RawMessage `json:"paths"`
				Security json.RawMessage                       `json:"security"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if len(bytes.TrimSpace(doc.Security)) == 0 || bytes.Equal(bytes.TrimSpace(doc.Security), []byte("[]")) {
				t.Fatal("missing global security definition")
			}
			for route, ops := range doc.Paths {
				for verb, op := range ops {
					switch verb {
					case "parameters", "$ref", "summary", "description", "servers":
						continue
					}
					if strings.HasPrefix(verb, "x-") {
						continue
					}
					key := strings.ToUpper(verb) + " " + path.Join("/", doc.BasePath, route)
					info, ok := routes[key]
					if !ok {
						t.Errorf("obsolete Swagger operation %s", key)
						continue
					}
					public, err := explicitPublic(op)
					if err != nil {
						t.Fatalf("%s: %v", key, err)
					}
					if public == info.withJWT {
						t.Errorf("%s: JWT 鉴权声明与路由不一致", key)
					}
					delete(routes, key)
				}
			}
			for key := range routes {
				t.Errorf("missing Swagger operation %s", key)
			}
		})
	}
}
