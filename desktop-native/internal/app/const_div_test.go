package app

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"strings"
	"testing"
)

type noImports struct{}

func (noImports) Import(path string) (*types.Package, error) {
	return nil, &types.Error{Msg: "not needed: " + path}
}

// Two whole-number constants divide as integers in Go: with textXs at 11,
// `18 / textXs` is 1, not 1.64. A line height written so drew the wrapped
// lines of a diff at 11 px in rows counted at 18, one over the other
// (postmortem 766). Sizes here are named constants that turn from 11.375 to
// 11 in one edit, so in a call that takes a ratio no constant division may
// drop its remainder: write float32(a) / b, or 18.0 / b.
func TestConstantDivisionKeepsItsFraction(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(f fs.FileInfo) bool {
		n := f.Name()
		for _, os := range []string{"_windows", "_linux", "_other", "_stub", "_unix", "_nodarwin"} {
			if strings.HasSuffix(n, os+".go") {
				return false
			}
		}
		return !strings.HasSuffix(n, "_test.go") && !strings.HasPrefix(n, "sz_emoji_data")
	}, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkg := pkgs["app"]
	if pkg == nil {
		t.Fatal("package app was not read")
	}
	files := make([]*ast.File, 0, len(pkg.Files))
	for _, f := range pkg.Files {
		files = append(files, f)
	}
	info := types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: noImports{}, Error: func(error) {}, IgnoreFuncBodies: false}
	_, _ = conf.Check("app", fset, files, &info) // imports are left out; constants need none

	whole := func(e ast.Expr) (constant.Value, bool) {
		tv := info.Types[e]
		b, ok := tv.Type.(*types.Basic)
		return tv.Value, ok && tv.Value != nil && b.Kind() == types.UntypedInt
	}
	ratio := map[string]bool{"LineHeight": true, "TransformOrigin": true, "Opacity": true, "Scale": true, "Alpha": true}
	seen := 0
	check := func(e ast.Expr) {
		seen++
		ast.Inspect(e, func(n ast.Node) bool {
			b, ok := n.(*ast.BinaryExpr)
			if !ok || b.Op != token.QUO {
				return true
			}
			x, ok1 := whole(b.X)
			y, ok2 := whole(b.Y)
			if ok1 && ok2 && constant.Sign(y) != 0 && constant.Sign(constant.BinaryOp(x, token.REM, y)) != 0 {
				t.Errorf("%s: %s / %s is a whole-number division: its remainder is lost", fset.Position(b.Pos()), x, y)
			}
			return true
		})
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if s, ok := n.Fun.(*ast.SelectorExpr); ok && ratio[s.Sel.Name] {
					for _, e := range n.Args {
						check(e)
					}
				}
			case *ast.KeyValueExpr:
				if k, ok := n.Key.(*ast.Ident); ok && ratio[k.Name] {
					check(n.Value)
				}
			case *ast.ValueSpec: // const xLH = 18 / textXs
				for i, id := range n.Names {
					if i < len(n.Values) && (strings.HasSuffix(id.Name, "LH") || strings.HasPrefix(id.Name, "lh")) {
						check(n.Values[i])
					}
				}
			}
			return true
		})
	}
	if seen < 500 {
		t.Fatalf("only %d ratios were seen: the check reads too little", seen)
	}
}
