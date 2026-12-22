package core

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/njdaniel/conch-agents/internal/conchsrc"
)

// vectors reads one file of this repository's own test cases. An unknown field
// is an error, so that a misspelled one can't weaken a case.
func vectors(t *testing.T, file string, into any) {
	t.Helper()
	data, err := os.ReadFile("../vectors/" + file)
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}

func TestMentionVectors(t *testing.T) {
	var file struct {
		Version int
		About   string
		Cases   []struct {
			Text, Name string
			Want       bool
		}
	}
	vectors(t, "mentions.json", &file)
	if file.Version != 1 || len(file.Cases) == 0 {
		t.Fatalf("version %d with %d cases", file.Version, len(file.Cases))
	}
	for _, c := range file.Cases {
		if got := Mentions(c.Text, c.Name); got != c.Want {
			t.Errorf("Mentions(%q, %q) = %v", c.Text, c.Name, got)
		}
	}
}

func TestMentionsMatchConch(t *testing.T) {
	var cases []struct {
		Body, Name string
		Want       *bool
	}
	data := conchsrc.ReadFile(t, "pkg/schema/testdata/rules/mentions.json")
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		if c.Want == nil {
			t.Fatal("a case has no expectation: the fixture's format has changed")
		}
		if got := Mentions(c.Body, c.Name); got != *c.Want {
			t.Errorf("Mentions(%q, %q) = %v", c.Body, c.Name, got)
		}
	}
}

// FuzzMentions compares the rule with the regular expression that defines it.
// Go has no lookahead, but consuming the last boundary can't change whether
// there is a match when each "@" is tried on its own.
func FuzzMentions(f *testing.F) {
	for _, s := range [][2]string{
		{"@moss", "moss"}, {"x@moss @MOSS!", "moss"}, {"@@a", "@a"}, {"\ufeff@Σ\u2028", "ς"},
		{"@a @a", "a @a"}, {"@\u0130", "i"}, {"@", ""}, {"\u0085@k", "\u212a"},
	} {
		f.Add(s[0], s[1])
	}
	const boundary = `[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}.,!?;:'"()\[\]{}<>]`
	f.Fuzz(func(t *testing.T, text, name string) {
		if !utf8.ValidString(text) || !utf8.ValidString(name) || len(name) > 200 {
			t.Skip() // JSON can't carry invalid text
		}
		want := false
		if name != "" {
			re := regexp.MustCompile(`^(?:` + boundary + `)?@(?i:` + regexp.QuoteMeta(name) + `)(?:` + boundary + `|$)`)
			for i := range text {
				// Try a match at the start, or at each boundary before an "@".
				if (i == 0 || !strings.HasPrefix(text[i:], "@")) && re.MatchString(text[i:]) {
					want = true
				}
			}
		}
		if got := Mentions(text, name); got != want {
			t.Errorf("Mentions(%q, %q) = %v", text, name, got)
		}
	})
}
