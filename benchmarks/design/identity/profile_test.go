package identityproto

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamples(t *testing.T) {
	fs, _ := filepath.Glob("examples/*.json")
	if len(fs) != 4 {
		t.Fatal("expected 4 examples, got", len(fs))
	}
	for _, f := range fs {
		b, _ := os.ReadFile(f)
		p, h, err := Parse(b)
		if err != nil {
			t.Fatal(f, err)
		}
		r := Render(p)
		t.Logf("%s file=%dB prompt=%d chars %d words ~%d tok reminder=%d chars %s", f, len(b), len(r), len(strings.Fields(r)), (len(r)+3)/4, len(p.Persona.Reminder), h[:15])
	}
}
func TestBad(t *testing.T) {
	b, _ := os.ReadFile("examples/personal-assistant.json")
	s := string(b)
	for n, x := range map[string]string{
		"dup":      strings.Replace(s, `"revision": 1,`, `"revision": 1, "revision": 2,`, 1),
		"casefold": strings.Replace(s, `"revision": 1,`, `"revision": 1, "Revision": 2,`, 1),
		"grant":    strings.Replace(s, `"revision": 1,`, `"revision": 1, "grants": ["*"],`, 1),
		"api_key":  strings.Replace(s, `"revision": 1,`, `"revision": 1, "api_key": "x",`, 1),
		"trailing": s + "{}",
		"bidi":     strings.Replace(s, "Wren", "W\u202eren", 1),
		"tag":      strings.Replace(s, "Wren", "W\U000E0041ren", 1),
		"deep":     strings.Replace(s, `"revision": 1,`, `"revision": 1, "x": [[[[[[[[1]]]]]]]],`, 1),
		"big":      s + strings.Repeat(" ", maxFile),
	} {
		if _, _, err := Parse([]byte(x)); err == nil {
			t.Error("accepted", n)
		}
	}
}
func BenchmarkParse(b *testing.B) {
	d, _ := os.ReadFile("examples/personal-assistant.json")
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := Parse(d); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkRender(b *testing.B) {
	d, _ := os.ReadFile("examples/personal-assistant.json")
	p, _, _ := Parse(d)
	b.ReportAllocs()
	for b.Loop() {
		_ = Render(p)
	}
}
