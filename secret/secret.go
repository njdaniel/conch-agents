// Package secret loads credentials and keeps them out of output.
package secret

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"syscall"
)

// Error is why a secret couldn't be loaded. It names no file, variable or value.
type Error uint8

const (
	Missing    Error = iota + 1 // the variable is unset, or there is no such file
	Unreadable                  // the file couldn't be read, or isn't a regular file
	Exposed                     // the file's group or others have some access to it
	Malformed                   // empty, too long, or not printable ASCII without spaces
)

var errorNames = [...]string{
	Missing:    "missing",
	Unreadable: "unreadable",
	Exposed:    "exposed",
	Malformed:  "malformed",
}

func (e Error) Error() string {
	if int(e) < len(errorNames) && errorNames[e] != "" {
		return "secret: " + errorNames[e]
	}
	return "secret: invalid"
}

const redacted = "[redacted]"

// maxLen is far above any real key, and below the header limits of servers.
const maxLen = 4096

// Secret is a credential that prints as "[redacted]" in every form.
type Secret struct {
	// A function, because printers can't call our methods on a Secret held in
	// another type's unexported field, and look inside it instead. There fmt
	// prints this function's address. It would print a plain string, and
	// printers that follow pointers, such as go-spew, would print a *string.
	value func() string
}

// Reveal returns the credential, for the header that needs it and nothing else.
// The zero Secret is empty.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return s.value()
}

func (Secret) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, redacted) }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// FromEnv reads an environment variable.
func FromEnv(name string) (Secret, error) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return Secret{}, Missing
	}
	return parse(v)
}

// FromFile reads a file that only its owner can access.
//
// Symbolic links are followed, because secret managers use them. That is safe:
// the permissions checked are those of the file that was opened, so pointing
// the path elsewhere, before or after, can't get an exposed file accepted.
func FromFile(path string) (Secret, error) {
	// Without O_NONBLOCK, opening a named pipe would wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return Secret{}, Missing
	}
	if err != nil {
		return Secret{}, Unreadable
	}
	defer func() { _ = f.Close() }()
	return read(f)
}

// read takes an open file and no path, so it can't check one file and read another.
func read(f *os.File) (Secret, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Secret{}, Unreadable
	}
	if info.Mode().Perm()&0o077 != 0 {
		return Secret{}, Exposed
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLen+3)) // room for a line ending
	if err != nil {
		return Secret{}, Unreadable
	}
	return parse(string(b))
}

// parse drops one line ending, which editors add. Anything else unusual is
// refused, since it would break the header or the login.
func parse(v string) (Secret, error) {
	v = strings.TrimSuffix(strings.TrimSuffix(v, "\n"), "\r")
	if v == "" || len(v) > maxLen {
		return Secret{}, Malformed
	}
	for _, c := range []byte(v) {
		if c <= ' ' || c > '~' {
			return Secret{}, Malformed
		}
	}
	return Secret{func() string { return v }}, nil
}
