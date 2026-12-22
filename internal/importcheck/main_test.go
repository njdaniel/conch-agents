package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestImports(t *testing.T) {
	const conchRule, coreRule = "never import Conch", "core imports only the standard library"
	tests := []struct {
		name, file, imp, want string
	}{
		{"conch schema", "transport/a.go", "github.com/njdaniel/conch/pkg/schema", conchRule},
		{"conch root", "a.go", "github.com/njdaniel/conch", conchRule},
		{"conch in a test", "a_test.go", "github.com/njdaniel/conch/pkg/schema", conchRule},
		{"conch in core", "core/a.go", "github.com/njdaniel/conch/pkg/schema", conchRule},
		{"dependency in core", "core/a.go", "modernc.org/sqlite", coreRule},
		{"dependency in a core test", "core/a_test.go", "modernc.org/sqlite", coreRule},
		{"dependency below core", "core/sub/a.go", "golang.org/x/text", coreRule},
		{"own package in core", "core/a.go", self + "/state", coreRule},
		{"cgo in core", "core/a.go", "C", coreRule},

		{"standard library in core", "core/a.go", "encoding/json", ""},
		{"core in core", "core/a_test.go", self + "/core", ""},
		{"test helper in a core test", "core/a_test.go", self + "/internal/conchsrc", ""},
		{"dependency outside core", "state/a.go", "modernc.org/sqlite", ""},
		{"similar name to core", "corelike/a.go", "modernc.org/sqlite", ""},
		{"this module", "runner/a.go", self + "/core", ""},
		{"skipped testdata", "testdata/a.go", "github.com/njdaniel/conch", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			// The build tag shows that excluded files are checked too.
			write(t, root, tt.file, "//go:build never\n\npackage p\n\nimport _ \""+tt.imp+"\"\n")
			got, err := checkFiles(root)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected problems: %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tt.want) || !strings.HasPrefix(got[0], tt.file+":5:") {
				t.Fatalf("got %q, want one problem at %s:5 containing %q", got, tt.file, tt.want)
			}
		})
	}
}

func TestNestedModulesAreSkipped(t *testing.T) {
	root := t.TempDir()
	write(t, root, "nested/go.mod", "module nested\n")
	write(t, root, "nested/a.go", "package p\n\nimport _ \"github.com/njdaniel/conch\"\n")
	if got, err := checkFiles(root); err != nil || len(got) != 0 {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestModuleGraph(t *testing.T) {
	const head = "module example.com/m\n\ngo 1.26.0\n"
	tests := []struct {
		name, mod string
		want      []string
	}{
		{"clean", head, nil},
		{
			"conch",
			head + "require github.com/njdaniel/conch v0.0.0\nreplace github.com/njdaniel/conch => ./dep\n",
			[]string{"never depend on Conch", "replace directives"},
		},
		{
			"hidden by a replacement",
			head + "require example.com/x v0.0.0\nreplace example.com/x => ./dep\n",
			[]string{"replace directives"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "go.mod", tt.mod)
			write(t, root, "dep/go.mod", "module github.com/njdaniel/conch\n\ngo 1.26.0\n")
			got, err := checkModules(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %q, want %d problems", got, len(tt.want))
			}
			for i, want := range tt.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("got %q, want it to contain %q", got[i], want)
				}
			}
		})
	}
}
