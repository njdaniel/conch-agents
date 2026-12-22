package secret

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sentinel = "SENTINEL-do-not-print"

func write(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // not subject to umask
		t.Fatal(err)
	}
	return path
}

func TestFromEnv(t *testing.T) {
	t.Setenv("CONCH_AGENTS_TEST_KEY", sentinel)
	if s, err := FromEnv("CONCH_AGENTS_TEST_KEY"); err != nil || s.Reveal() != sentinel {
		t.Errorf("got %d bytes, %v", len(s.Reveal()), err)
	}
	if _, err := FromEnv("CONCH_AGENTS_TEST_UNSET"); err != Missing {
		t.Errorf("unset: got %v", err)
	}
	t.Setenv("CONCH_AGENTS_TEST_KEY", "")
	if _, err := FromEnv("CONCH_AGENTS_TEST_KEY"); err != Malformed {
		t.Errorf("empty: got %v", err)
	}
}

func TestFilePermissions(t *testing.T) {
	for mode, want := range map[os.FileMode]error{
		0o600: nil, 0o400: nil, 0o700: nil,
		0o604: Exposed, 0o602: Exposed, 0o601: Exposed, 0o640: Exposed, 0o620: Exposed, 0o610: Exposed, 0o644: Exposed,
	} {
		s, err := FromFile(write(t, sentinel+"\n", mode))
		if err != want {
			t.Errorf("%o: got %v, want %v", mode, err, want)
		}
		if (s.Reveal() == sentinel) != (want == nil) {
			t.Errorf("%o: wrong value", mode)
		}
	}
}

// What matters is the file that was opened, not what the path names now.
func TestPermissionsAreOfTheOpenedFile(t *testing.T) {
	exposed := write(t, sentinel, 0o644)
	f, err := os.Open(exposed)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := os.Rename(write(t, "decoy", 0o600), exposed); err != nil {
		t.Fatal(err)
	}
	if _, err := read(f); err != Exposed {
		t.Errorf("got %v", err)
	}
}

func TestSymlinks(t *testing.T) {
	for mode, want := range map[os.FileMode]error{0o600: nil, 0o644: Exposed} {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(write(t, sentinel, mode), link); err != nil {
			t.Fatal(err)
		}
		if _, err := FromFile(link); err != want {
			t.Errorf("link to %o: got %v, want %v", mode, err, want)
		}
	}
}

func TestNotAFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := FromFile(filepath.Join(dir, sentinel)); err != Missing {
		t.Errorf("missing: got %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := FromFile(dir); err != Unreadable {
		t.Errorf("directory: got %v", err)
	}
}

func TestContent(t *testing.T) {
	for content, want := range map[string]error{
		"k": nil, "k\n": nil, "k\r\n": nil,
		strings.Repeat("k", maxLen):          nil,
		strings.Repeat("k", maxLen) + "\r\n": nil,
		strings.Repeat("k", maxLen+1):        Malformed,
		strings.Repeat("k", maxLen*3):        Malformed,
		"":                                   Malformed,
		"\n":                                 Malformed,
		"k\n\n":                              Malformed,
		"a\nb":                               Malformed,
		"a b":                                Malformed,
		" k":                                 Malformed,
		"k\x00":                              Malformed,
		"ké":                                 Malformed,
	} {
		if _, err := FromFile(write(t, content, 0o600)); err != want {
			t.Errorf("%d bytes %.10q: got %v, want %v", len(content), content, err, want)
		}
	}
}

func TestSecretIsRedacted(t *testing.T) {
	s, err := parse(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	type config struct {
		Key    Secret
		hidden Secret // fmt can't call methods on this one
	}
	c := config{s, s}
	var log strings.Builder
	for _, h := range []slog.Handler{slog.NewTextHandler(&log, nil), slog.NewJSONHandler(&log, nil)} {
		slog.New(h).Info("x", "key", s, "ptr", &s, "config", c)
	}
	js, err := json.Marshal(map[string]any{"key": s, "ptr": &s, "config": c})
	if err != nil {
		t.Fatal(err)
	}
	out := log.String() + string(js)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		one := fmt.Sprintf(verb, s)
		if one != redacted {
			t.Errorf("%s printed %s", verb, one)
		}
		out += one + fmt.Sprintf(verb, &s) + fmt.Sprintf(verb, c) + fmt.Sprintf(verb, []Secret{s})
	}
	for _, bad := range []string{sentinel, fmt.Sprintf("%x", sentinel), fmt.Sprintf("%X", sentinel)} {
		if strings.Contains(out, bad) {
			t.Errorf("the secret was printed: %s", out)
		}
	}
	if (Secret{}).Reveal() != "" {
		t.Error("the zero Secret isn't empty")
	}
}

// Stands in for printers that use reflection to follow pointers and read
// unexported fields, such as go-spew.
func TestReflectionFindsNoText(t *testing.T) {
	s, err := parse(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case reflect.Func:
		default:
			t.Errorf("a %v can be read", v.Kind())
		}
	}
	walk(reflect.ValueOf(&s))
}

func TestErrorsAreCodes(t *testing.T) {
	for i := range 256 {
		if s := Error(i).Error(); strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_: ") != "" {
			t.Errorf("Error(%d) = %q", i, s)
		}
	}
}
