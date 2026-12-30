package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Packages below the composition layer must remain usable without GitOps.
// HTTP clients must not import platform policy or service implementations.
func TestPackageBoundaries(t *testing.T) {
	const prefix = "github.com/qlab-platform/qlab-core/internal/"
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel("..", path)
		if err != nil {
			return err
		}
		from, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			target, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			to, _, _ := strings.Cut(target, "/")
			if from == to {
				continue
			}
			if to == "gitops" || from == "clients" || ((from == "gateway" || from == "observability" || from == "environments") && (to == "gateway" || to == "observability" || to == "environments")) {
				t.Errorf("%s imports %s across a component boundary", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
