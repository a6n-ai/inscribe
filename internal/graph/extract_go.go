package graph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

type goExtractor struct{}

func (goExtractor) Lang() string { return "go" }

// Extract reads a Go file with go/parser. A file with syntax errors still yields what parsed.
func (goExtractor) Extract(path string, src []byte) ([]Symbol, []string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if f == nil {
		return nil, nil, err
	}
	var syms []Symbol
	add := func(name, kind string, pos token.Pos) {
		syms = append(syms, Symbol{Name: name, Kind: kind, Line: fset.Position(pos).Line})
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			// The parser recovers a half-typed func as a decl named "_".
			if d.Name.Name == "_" {
				continue
			}
			if d.Recv != nil && len(d.Recv.List) > 0 {
				add(recvName(d.Recv.List[0].Type)+"."+d.Name.Name, "method", d.Pos())
			} else {
				add(d.Name.Name, "func", d.Pos())
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					add(s.Name.Name, "type", s.Pos())
				case *ast.ValueSpec:
					kind := "var"
					if d.Tok == token.CONST {
						kind = "const"
					}
					for _, n := range s.Names {
						if n.Name != "_" {
							add(n.Name, kind, n.Pos())
						}
					}
				}
			}
		}
	}
	var imports []string
	for _, im := range f.Imports {
		if p, err := strconv.Unquote(im.Path.Value); err == nil {
			imports = append(imports, p)
		}
	}
	return syms, dedupe(imports), nil
}

// recvName returns the type name of a method receiver, without pointer or type arguments.
func recvName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.StarExpr:
		return recvName(e.X)
	case *ast.IndexExpr:
		return recvName(e.X)
	case *ast.IndexListExpr:
		return recvName(e.X)
	case *ast.Ident:
		return e.Name
	}
	return "?"
}
