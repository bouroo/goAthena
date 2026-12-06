// Package arch_test enforces the dependency rules of the plan: the kernel
// packages stay free of the server roles, and the roles never import each
// other. Cross-role traffic goes through the shared types instead.
package arch_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modulePath = "github.com/bouroo/goAthena"

// rules maps a package to the internal packages it must not import.
var rules = map[string][]string{
	// The compatibility kernel is pure: it knows nothing about the server.
	"internal/protocol": {
		"internal/net", "internal/auth", "internal/char", "internal/world",
		"internal/session", "internal/zone", "internal/persistence",
		"internal/data", "internal/platform", "internal/config",
	},
	// Game data is read-only: it never reaches the database or a listener.
	"internal/data": {
		"internal/net", "internal/auth", "internal/char", "internal/world",
		"internal/session", "internal/zone", "internal/persistence",
		"internal/config",
	},
	// The repositories own the schema: they know nothing above them.
	"internal/persistence": {
		"internal/net", "internal/auth", "internal/char", "internal/world",
		"internal/session", "internal/zone", "internal/config",
	},
	// The roles talk to each other through the shared store, never directly.
	"internal/auth":  {"internal/char", "internal/world"},
	"internal/char":  {"internal/auth", "internal/world"},
	"internal/world": {"internal/auth", "internal/char"},
}

func TestPackageDependencies(t *testing.T) {
	root := repoRoot(t)

	imports, err := packageImports(root)
	if err != nil {
		t.Fatalf("scan packages: %v", err)
	}

	for pkg, forbidden := range rules {
		got, ok := imports[pkg]
		if !ok {
			continue // the package does not exist yet
		}
		for _, dep := range got {
			for _, banned := range forbidden {
				if dep == banned {
					t.Errorf("%s imports %s: %s must not depend on it", pkg, dep, pkg)
				}
			}
		}
	}
}

// packageImports returns the internal imports of every package in the module.
func packageImports(root string) (map[string][]string, error) {
	out := make(map[string][]string)
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
		name := filepath.Base(path)
		if name == "testdata" || strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		pkg, ok := importSet(path)
		if !ok {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = pkg
		return nil
	})
	return out, err
}

// importSet collects the module-local imports of the Go files in a directory.
func importSet(dir string) ([]string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	fset := token.NewFileSet()
	var found []*ast.ImportSpec
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			continue
		}
		found = append(found, file.Imports...)
	}
	if len(found) == 0 {
		return nil, false
	}
	var local []string
	for _, spec := range found {
		path := strings.Trim(spec.Path.Value, `"`)
		if !strings.HasPrefix(path, modulePath+"/") {
			continue
		}
		local = append(local, strings.TrimPrefix(path, modulePath+"/"))
	}
	return local, true
}

// repoRoot is the module root, two levels above this package.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	root := filepath.Join(wd, "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("go.mod not found at %s: %v", root, err)
	}
	return root
}
