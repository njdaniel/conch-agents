// Command importcheck enforces two import rules that the compiler can't:
//
//   - Nothing imports Conch, or depends on it. Conch is AGPL-3.0, so even its
//     schema package would bring those terms into this MIT library.
//   - Code under core/ imports only the standard library and core itself. Its
//     tests may also use this module's own packages.
//
// It reads every Go file whatever its build tags, and the module graph. Nested
// modules, such as benchmarks and tools, are not part of the library and are
// skipped.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	self  = "github.com/njdaniel/conch-agents"
	conch = "github.com/njdaniel/conch"
)

func main() {
	problems, err := check(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "importcheck:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

// check returns every rule broken by the module rooted at root.
func check(root string) ([]string, error) {
	files, err := checkFiles(root)
	if err != nil {
		return nil, err
	}
	modules, err := checkModules(root)
	if err != nil {
		return nil, err
	}
	return append(files, modules...), nil
}

func checkFiles(root string) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			// The go command ignores these directories too.
			name := d.Name()
			if name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			_, err := os.Stat(filepath.Join(path, "go.mod"))
			if err == nil {
				return filepath.SkipDir
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range f.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if why := broken(rel, imp); why != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: %q: %s", rel, fset.Position(spec.Pos()).Line, imp, why))
			}
		}
		return nil
	})
	return problems, err
}

// broken says which rule an import breaks, or returns "". file is slash-separated
// and relative to the module root.
func broken(file, imp string) string {
	if within(imp, conch) {
		return "never import Conch (AGPL-3.0)"
	}
	if !strings.HasPrefix(file, "core/") || standard(imp) || within(imp, self+"/core") {
		return ""
	}
	if strings.HasSuffix(file, "_test.go") && within(imp, self) {
		return ""
	}
	return "core imports only the standard library"
}

// within reports whether path is base or below it. "conch-agents" is not
// within "conch".
func within(path, base string) bool {
	return path == base || strings.HasPrefix(path, base+"/")
}

// standard reports whether imp is a standard library path. Those have no dot in
// their first element. "C" means cgo, which core may not use.
func standard(imp string) bool {
	first, _, _ := strings.Cut(imp, "/")
	return imp != "C" && !strings.Contains(first, ".")
}

// checkModules looks at the whole module graph, so an indirect dependency on
// Conch is caught. Replacements are refused because one could hide Conch behind
// another path, and because they don't apply to applications using the library.
func checkModules(root string) ([]string, error) {
	cmd := exec.Command("go", "list", "-m", "-json", "all")
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -m all: %w", err)
	}
	var problems []string
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for {
		var m struct {
			Path    string
			Replace *struct{ Path string }
		}
		if err := dec.Decode(&m); errors.Is(err, io.EOF) {
			return problems, nil
		} else if err != nil {
			return nil, fmt.Errorf("go list -m all: %w", err)
		}
		if within(m.Path, conch) {
			problems = append(problems, fmt.Sprintf("go.mod: %s: never depend on Conch (AGPL-3.0)", m.Path))
		}
		if m.Replace != nil {
			problems = append(problems, fmt.Sprintf("go.mod: %s => %s: replace directives are not allowed", m.Path, m.Replace.Path))
		}
	}
}
