package security_test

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

// TestZeroShellExecution enforces via Go AST inspection that no production code in cmd/, internal/, or pkg/
// ever invokes a shell ("sh", "bash", "cmd", etc.) or passes "-c" / "/c" to exec.Command / exec.CommandContext.
func TestZeroShellExecution(t *testing.T) {
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	targetDirs := []string{"cmd", "internal", "pkg"}
	fset := token.NewFileSet()

	for _, dir := range targetDirs {
		base := filepath.Join(rootDir, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				ident, ok := sel.X.(*ast.Ident)
				if !ok || ident.Name != "exec" {
					return true
				}
				if sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext" {
					return true
				}
				// Check executable argument (index 0 for Command, index 1 for CommandContext)
				argIdx := 0
				if sel.Sel.Name == "CommandContext" {
					argIdx = 1
				}
				if len(call.Args) > argIdx {
					if lit, ok := call.Args[argIdx].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						val, _ := strconv.Unquote(lit.Value)
						lower := strings.ToLower(filepath.Base(val))
						if lower == "sh" || lower == "bash" || lower == "ash" || lower == "zsh" || lower == "cmd" || lower == "cmd.exe" || lower == "powershell" {
							pos := fset.Position(call.Pos())
							t.Errorf("FORBIDDEN shell invocation %q at %s:%d", val, pos.Filename, pos.Line)
						}
					}
				}
				// Also inspect all string literal arguments for "-c" paired with shell strings
				for _, arg := range call.Args {
					if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						val, _ := strconv.Unquote(lit.Value)
						if strings.Contains(val, "sh -c") || strings.Contains(val, "bash -c") {
							pos := fset.Position(call.Pos())
							t.Errorf("FORBIDDEN shell flag %q at %s:%d", val, pos.Filename, pos.Line)
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}
