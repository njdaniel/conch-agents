// Package identityproto is a disposable prototype for docs/design/identity.md.
// It is not library code. It covers the structural parsing rules and prompt size only.
package identityproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxFile = 32 << 10

type Style struct {
	Tone      []string `json:"tone,omitempty"`
	Verbosity string   `json:"verbosity,omitempty"`
	Humor     string   `json:"humor,omitempty"`
	Language  string   `json:"language,omitempty"`
}
type Persona struct {
	Role         string   `json:"role"`
	Goals        []string `json:"goals,omitempty"`
	Style        Style    `json:"style,omitzero"`
	Instructions []string `json:"instructions,omitempty"`
	Examples     []struct {
		User  string `json:"user"`
		Agent string `json:"agent"`
	} `json:"examples,omitempty"`
	Reminder  string `json:"reminder,omitempty"`
	Fictional bool   `json:"fictional,omitempty"`
}
type Profile struct {
	Schema      string  `json:"schema"`
	ID          string  `json:"id"`
	Revision    int64   `json:"revision"`
	Name        string  `json:"name"`
	Disclosure  string  `json:"disclosure"`
	Persona     Persona `json:"persona"`
	Interaction struct {
		Initiative string   `json:"initiative,omitempty"`
		Modes      []string `json:"modes,omitempty"`
	} `json:"interaction,omitzero"`
	Overridable []string `json:"overridable,omitempty"`
	Requests    struct {
		Capabilities []string `json:"capabilities,omitempty"`
		Memory       []string `json:"memory,omitempty"`
		Model        struct {
			MinContext int      `json:"min_context,omitempty"`
			Needs      []string `json:"needs,omitempty"`
		} `json:"model,omitzero"`
		Voice string `json:"voice,omitempty"`
	} `json:"requests,omitzero"`
	Likeness struct {
		Basis string `json:"basis"`
		Of    string `json:"of,omitempty"`
	} `json:"likeness"`
	Origin struct {
		Parent  string `json:"parent,omitempty"`
		License string `json:"license,omitempty"`
		Source  string `json:"source,omitempty"`
	} `json:"origin,omitzero"`
}

// checkKeys walks tokens: rejects duplicate (also case-folded duplicate) keys and depth > 6.
func checkKeys(d *json.Decoder, depth int) error {
	if depth > 6 {
		return errors.New("too deep")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			s := k.(string)
			if s != strings.ToLower(s) || seen[s] {
				return errors.New("duplicate or non-canonical key")
			}
			seen[s] = true
			if err := checkKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := checkKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}

func Parse(b []byte) (*Profile, string, error) {
	if len(b) > maxFile {
		return nil, "", errors.New("too large")
	}
	if !utf8.Valid(b) {
		return nil, "", errors.New("not utf-8")
	}
	if err := checkKeys(json.NewDecoder(bytes.NewReader(b)), 0); err != nil {
		return nil, "", err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var p Profile
	if err := d.Decode(&p); err != nil {
		return nil, "", errors.New("unknown field or wrong type")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, "", errors.New("trailing data")
	}
	if p.Schema != "conch-agents.profile.v1" || p.ID == "" || p.Revision < 1 {
		return nil, "", errors.New("header")
	}
	c, err := json.Marshal(p)
	if err != nil {
		return nil, "", err
	}
	for _, r := range string(c) {
		if unicode.Is(unicode.Bidi_Control, r) || (unicode.Is(unicode.Cf, r) && r != 0x200c && r != 0x200d) {
			return nil, "", errors.New("format or bidi control")
		}
	}
	s := sha256.Sum256(c)
	return &p, "sha256:" + hex.EncodeToString(s[:]), nil
}

func Render(p *Profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s, an AI agent. %s\n", p.Name, p.Persona.Role)
	if len(p.Persona.Goals) > 0 {
		b.WriteString("Goals:\n")
	}
	for _, g := range p.Persona.Goals {
		fmt.Fprintf(&b, "- %s\n", g)
	}
	s := p.Persona.Style
	fmt.Fprintf(&b, "Style: %s; %s length; humor %s.\n", strings.Join(s.Tone, ", "), s.Verbosity, s.Humor)
	for _, i := range p.Persona.Instructions {
		fmt.Fprintf(&b, "- %s\n", i)
	}
	for _, e := range p.Persona.Examples {
		fmt.Fprintf(&b, "Example\nThem: %s\nYou: %s\n", e.User, e.Agent)
	}
	return b.String()
}
