package api

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The API reference shows each operation's required permission. Handlers
// check it in their bodies with require(ctx, perm), so the mapping is read
// from the source here and kept in permissions_gen.go, which
// annotateOperation turns into the x-permission extension. Regenerate with
//
//	go test ./internal/api -run TestOperationPermissions -update-permissions
var updatePermissions = flag.Bool("update-permissions", false, "rewrite permissions_gen.go")

func TestOperationPermissions(t *testing.T) {
	got, err := scanOperationPermissions(".", filepath.Join("..", "auth", "rbac.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := renderOperationPermissions(got)
	if *updatePermissions {
		if err := os.WriteFile("permissions_gen.go", src, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	cur, err := os.ReadFile("permissions_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cur, src) {
		t.Fatal("permissions_gen.go is out of date: go test ./internal/api -run TestOperationPermissions -update-permissions")
	}
	// Every registered operation is in the map.
	b, err := OpenAPISpec()
	if err != nil {
		t.Fatal(err)
	}
	for id := range got {
		if !bytes.Contains(b, []byte(`"operationId": "`+id+`"`)) {
			t.Errorf("scanned operation %s is not in the spec", id)
		}
	}
	if n := bytes.Count(b, []byte(`"operationId": "`)); n != len(got) {
		t.Errorf("spec has %d operations, scan found %d", n, len(got))
	}
}

// scanOperationPermissions maps each huma.Register operation ID to the
// permissions its handler passes to require ("" = any signed-in user). An
// operation that never calls require is public.
func scanOperationPermissions(dir, rbacFile string) (map[string]opAuth, error) {
	fset := token.NewFileSet()
	perms, err := permissionConstants(fset, rbacFile)
	if err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	funcs := map[string]*ast.BlockStmt{} // package funcs and Server methods
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") || strings.HasSuffix(m, "permissions_gen.go") {
			continue
		}
		f, err := parser.ParseFile(fset, m, nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				funcs[funcKey(fd)] = fd.Body
			}
		}
	}
	out := map[string]opAuth{}
	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || (fd.Recv == nil && osHelpers[fd.Name.Name]) {
				continue // the registration helpers themselves take the ID and the permission as arguments
			}
			// Local helpers such as `interactive := func(ctx) ...`.
			locals := map[string]*ast.BlockStmt{}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
					if id, ok := as.Lhs[0].(*ast.Ident); ok {
						if fl, ok := as.Rhs[0].(*ast.FuncLit); ok {
							locals[id.Name] = fl.Body
						}
					}
				}
				return true
			})
			var walkErr error
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				// The OS settings register through helpers (opGet, opSet, opQueue, opPower, opJobAction): the operation ID is a
				// literal argument and the permission a literal auth.Perm... argument.
				if ok {
					if fn, isIdent := call.Fun.(*ast.Ident); isIdent && osHelpers[fn.Name] && len(call.Args) > 2 {
						if bl, isLit := call.Args[1].(*ast.BasicLit); isLit {
							id, _ := strconv.Unquote(bl.Value)
							a := opAuth{Public: true}
							for _, arg := range call.Args[2:] {
								if sel, isSel := arg.(*ast.SelectorExpr); isSel {
									if p, known := perms[sel.Sel.Name]; known {
										a = opAuth{Permissions: []string{p}}
									}
								}
							}
							out[id] = a
							return true
						}
					}
				}
				if !ok || !isSelector(call.Fun, "huma", "Register") || len(call.Args) != 3 {
					return true
				}
				id := operationID(call.Args[1])
				if id == "" {
					walkErr = fmt.Errorf("%s: huma.Register without a literal OperationID", fset.Position(call.Pos()))
					return false
				}
				var body *ast.BlockStmt
				switch h := call.Args[2].(type) {
				case *ast.FuncLit:
					body = h.Body
				case *ast.SelectorExpr:
					body = funcs["Server."+h.Sel.Name]
				case *ast.Ident:
					body = funcs[h.Name]
					if lb := locals[h.Name]; lb != nil {
						body = lb
					}
				}
				if body == nil {
					walkErr = fmt.Errorf("%s: cannot resolve the handler of %s", fset.Position(call.Pos()), id)
					return false
				}
				c := &requireCollector{funcs: funcs, locals: locals, perms: perms, seen: map[visit]bool{}}
				c.block(body, false)
				if c.err != nil {
					walkErr = fmt.Errorf("%s: %w", id, c.err)
					return false
				}
				out[id] = c.result()
				return true
			})
			if walkErr != nil {
				return nil, walkErr
			}
		}
	}
	return out, nil
}

type visit struct {
	body *ast.BlockStmt
	cond bool
}

// requireCollector records the require calls in a handler and in the
// package functions, Server methods and local helpers it calls. A require
// in a top-level statement (or an if's init or condition) always runs; one
// nested in a branch, loop or closure is conditional.
type requireCollector struct {
	funcs, locals map[string]*ast.BlockStmt
	perms         map[string]string
	seen          map[visit]bool
	called        bool
	always, cond  []string
	err           error
}

func (c *requireCollector) result() opAuth {
	a := opAuth{Public: !c.called, Permissions: c.always}
	for _, p := range c.cond {
		if !contains(a.Permissions, p) && !contains(a.Conditional, p) {
			a.Conditional = append(a.Conditional, p)
		}
	}
	sort.Strings(a.Permissions)
	sort.Strings(a.Conditional)
	return a
}

func (c *requireCollector) block(b *ast.BlockStmt, cond bool) {
	if b == nil || c.seen[visit{b, cond}] {
		return
	}
	c.seen[visit{b, cond}] = true
	for _, st := range b.List {
		switch s := st.(type) {
		case *ast.IfStmt:
			if s.Init != nil {
				c.node(s.Init, cond)
			}
			c.node(s.Cond, cond)
			c.node(s.Body, true)
			if s.Else != nil {
				c.node(s.Else, true)
			}
		case *ast.AssignStmt, *ast.ExprStmt, *ast.DeclStmt, *ast.ReturnStmt:
			c.node(s, cond)
		default:
			c.node(s, true)
		}
	}
}

func (c *requireCollector) node(n ast.Node, cond bool) {
	ast.Inspect(n, func(n ast.Node) bool {
		if c.err != nil {
			return false
		}
		switch v := n.(type) {
		case *ast.FuncLit:
			c.block(v.Body, true)
			return false
		case *ast.BlockStmt:
			c.block(v, cond)
			return false
		case *ast.CallExpr:
			switch fn := v.Fun.(type) {
			case *ast.Ident:
				// haAuthorize is the HA operations' seam over require.
				if (fn.Name == "require" || fn.Name == "haAuthorize") && len(v.Args) == 2 {
					c.called = true
					p, err := permissionArg(v.Args[1], c.perms)
					if err != nil {
						c.err = err
						return false
					}
					if p == "" {
						return true
					}
					if cond {
						c.cond = append(c.cond, p)
					} else if !contains(c.always, p) {
						c.always = append(c.always, p)
					}
					return true
				}
				if lb := c.locals[fn.Name]; lb != nil {
					c.block(lb, cond)
				} else {
					c.block(c.funcs[fn.Name], cond)
				}
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok && x.Name == "s" {
					c.block(c.funcs["Server."+fn.Sel.Name], cond)
				}
			}
		}
		return true
	})
}

func funcKey(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	t := fd.Recv.List[0].Type
	if st, ok := t.(*ast.StarExpr); ok {
		t = st.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return "?." + fd.Name.Name
}

func permissionArg(e ast.Expr, perms map[string]string) (string, error) {
	switch v := e.(type) {
	case *ast.BasicLit:
		return strconv.Unquote(v.Value)
	case *ast.SelectorExpr:
		if p, ok := perms[v.Sel.Name]; ok {
			return p, nil
		}
	}
	return "", fmt.Errorf("unrecognised permission argument %T", e)
}

func permissionConstants(fset *token.FileSet, file string) (map[string]string, error) {
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if i < len(vs.Values) {
					if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
						out[n.Name], _ = strconv.Unquote(bl.Value)
					}
				}
			}
		}
	}
	return out, nil
}

func operationID(e ast.Expr) string {
	cl, ok := e.(*ast.CompositeLit)
	if !ok {
		return ""
	}
	for _, el := range cl.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "OperationID" {
			if bl, ok := kv.Value.(*ast.BasicLit); ok {
				s, _ := strconv.Unquote(bl.Value)
				return s
			}
		}
	}
	return ""
}

func isSelector(e ast.Expr, pkg, name string) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && x.Name == pkg && s.Sel.Name == name
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func renderOperationPermissions(m map[string]opAuth) []byte {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b bytes.Buffer
	b.WriteString("// Code generated by TestOperationPermissions; DO NOT EDIT.\n\npackage api\n\n")
	b.WriteString("// operationAuth maps operation IDs to the permissions their handlers check.\n")
	b.WriteString("var operationAuth = map[string]opAuth{\n")
	for _, id := range ids {
		a := m[id]
		fmt.Fprintf(&b, "\t%q: {", id)
		var parts []string
		if a.Public {
			parts = append(parts, "Public: true")
		}
		if len(a.Permissions) > 0 {
			q := make([]string, len(a.Permissions))
			for i, p := range a.Permissions {
				q[i] = strconv.Quote(p)
			}
			parts = append(parts, "Permissions: []string{"+strings.Join(q, ", ")+"}")
		}
		if len(a.Conditional) > 0 {
			q := make([]string, len(a.Conditional))
			for i, p := range a.Conditional {
				q[i] = strconv.Quote(p)
			}
			parts = append(parts, "Conditional: []string{"+strings.Join(q, ", ")+"}")
		}
		b.WriteString(strings.Join(parts, ", "))
		b.WriteString("},\n")
	}
	b.WriteString("}\n")
	src, err := format.Source(b.Bytes())
	if err != nil {
		panic(err)
	}
	return src
}

// osHelpers are the registration helpers of os_handlers.go.
var osHelpers = map[string]bool{"opGet": true, "opSet": true, "opQueue": true, "opPower": true, "opJobAction": true}
