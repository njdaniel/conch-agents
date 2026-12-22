package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Mentions reports whether text mentions name by Conch's rule: an "@" and then
// the name, with a boundary on each side. A boundary is the start or end of the
// text, a space, or one of .,!?;:'"()[]{}<>. Letter case doesn't matter, but
// nothing else is normalized. An empty name is never mentioned.
//
// Pass the current display name, which can change.
func Mentions(text, name string) bool {
	if name == "" {
		return false
	}
	before := true // the start of the text is a boundary
	for i, r := range text {
		if r == '@' && before {
			if rest, ok := cutName(text[i+1:], name); ok {
				after, _ := utf8.DecodeRuneInString(rest)
				if rest == "" || isBoundary(after) {
					return true
				}
			}
		}
		before = isBoundary(r)
	}
	return false
}

// cutName returns what follows name at the start of text.
func cutName(text, name string) (rest string, ok bool) {
	for _, want := range name {
		got, size := utf8.DecodeRuneInString(text)
		if size == 0 || !sameLetter(got, want) {
			return "", false
		}
		text = text[size:]
	}
	return text, true
}

// sameLetter compares one code point under Unicode simple case folding, as a
// browser does. strings.ToLower would not do: it splits the Greek sigmas and
// joins the Turkish dotted I to a plain one.
func sameLetter(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// isBoundary uses JavaScript's list of spaces, because the rule is a browser's.
// unicode.IsSpace differs: it has U+0085 and lacks U+FEFF.
func isBoundary(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', '\u2028', '\u2029', '\ufeff':
		return true
	}
	return unicode.Is(unicode.Zs, r) || strings.ContainsRune(`.,!?;:'"()[]{}<>`, r)
}
