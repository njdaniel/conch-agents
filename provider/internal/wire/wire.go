// Package wire holds what the model adapters share: checking a request before
// it is sent, and reading an answer that nobody vouches for.
package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
)

const (
	// MaxResponse is the most bytes an answer may have, reasoning included.
	MaxResponse = 1 << 20

	maxDepth = 32
	maxModel = 200
)

const modelChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-:/@+"

// CheckModel accepts names made of plain characters, since a name is shown to
// people. It refuses Ollama's names for cloud models on a local endpoint: a
// local Ollama sends everything for those to ollama.com.
func CheckModel(name string, h core.Hosting) error {
	if name == "" || len(name) > maxModel || strings.Trim(name, modelChars) != "" {
		return provider.InvalidModel
	}
	if h != core.HostingHosted {
		tag := strings.ToLower(name[strings.LastIndex(name, ":")+1:])
		if strings.Contains(name, ":") && (tag == "cloud" || strings.HasSuffix(tag, "-cloud")) {
			return provider.NotLocal
		}
	}
	return nil
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Messages puts the system text first. It refuses a request with no output
// limit, because servers read a zero or negative one as unlimited, and one with
// no messages, because Ollama takes that as an order to load a model.
func Messages(r core.ChatRequest) ([]Message, error) {
	// Written so that NaN is refused too.
	if r.MaxOutputTokens <= 0 || !(r.Temperature >= 0 && r.Temperature <= 2) || len(r.Messages) == 0 {
		return nil, Fail(core.ProviderRefused)
	}
	var out []Message
	if r.System != "" {
		out = append(out, Message{"system", r.System})
	}
	for _, m := range r.Messages {
		if m.Role != core.RoleUser && m.Role != core.RoleAssistant {
			return nil, Fail(core.ProviderRefused)
		}
		out = append(out, Message{m.Role.String(), m.Text})
	}
	return out, nil
}

// Fail makes the only kind of error that an adapter returns.
func Fail(k core.ProviderErrorKind) error { return &core.ProviderError{Kind: k} }

// Object is a JSON object whose keys are matched exactly.
type Object map[string]any

// Post makes one attempt and returns the answer's top-level object.
func Post(ctx context.Context, c *provider.Client, path string, header http.Header, in any) (Object, error) {
	var raw json.RawMessage
	if err := c.PostJSON(ctx, path, header, in, &raw); err != nil {
		return nil, err
	}
	answer, ok := parse(raw)
	if !ok {
		return nil, Fail(core.ProviderBadResponse)
	}
	// Some servers report a failure with status 200.
	if answer["error"] != nil {
		return nil, Fail(core.ProviderUnavailable)
	}
	return answer, nil
}

// parse is stricter than encoding/json, which takes the last of two equal keys,
// ignores the case of keys and repairs invalid UTF-8. Two readers of such an
// answer could disagree about what it says.
func parse(raw []byte) (Object, bool) {
	if !utf8.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, ok := value(d, maxDepth)
	if _, err := d.Token(); !ok || err != io.EOF {
		return nil, false
	}
	o, ok := v.(Object)
	return o, ok
}

func value(d *json.Decoder, depth int) (any, bool) {
	t, err := d.Token()
	if err != nil {
		return nil, false
	}
	open, ok := t.(json.Delim)
	if !ok {
		return t, true
	}
	if depth == 0 {
		return nil, false
	}
	object, list := Object{}, []any{}
	for d.More() {
		var key string
		if open == '{' {
			k, err := d.Token()
			if err != nil {
				return nil, false
			}
			key, _ = k.(string)
			if _, repeated := object[key]; repeated {
				return nil, false
			}
		}
		v, ok := value(d, depth-1)
		if !ok {
			return nil, false
		}
		if open == '{' {
			object[key] = v
		} else {
			list = append(list, v)
		}
	}
	if _, err := d.Token(); err != nil { // the closing bracket
		return nil, false
	}
	if open == '{' {
		return object, true
	}
	return list, true
}

// reasoning marks text in which a server left the model's private reasoning
// instead of separating it.
var reasoning = []string{"<think>", "</think>", "<thinking>", "</thinking>", "[think]", "[/think]", "<|channel|>"}

// Text returns a message's text. It fails if there is none, if the message asks
// for a tool, since none was offered, or if the text shows the model's
// reasoning. Separate reasoning fields are never read.
func Text(message Object) (string, error) {
	text, ok := message["content"].(string)
	if role := message["role"]; !ok || strings.TrimSpace(text) == "" || (role != nil && role != "assistant") {
		return "", Fail(core.ProviderBadResponse)
	}
	if calls, ok := message["tool_calls"].([]any); message["function_call"] != nil ||
		len(calls) > 0 || (!ok && message["tool_calls"] != nil) {
		return "", Fail(core.ProviderBadResponse)
	}
	lower := strings.ToLower(text)
	for _, mark := range reasoning {
		if strings.Contains(lower, mark) {
			return "", Fail(core.ProviderBadResponse)
		}
	}
	return text, nil
}

// Stop reads why the model stopped. Any reason but these two means that the
// text can't be trusted to be an answer.
func Stop(reason any) (core.StopReason, error) {
	switch reason {
	case "stop":
		return core.StopEnd, nil
	case "length":
		return core.StopLength, nil
	}
	return 0, Fail(core.ProviderBadResponse)
}

// Usage returns nil, meaning unknown, unless both values are whole, positive and
// plausible. Zero counts as unknown, because servers write it, or leave the
// field out, when they don't know. No real answer took zero tokens.
func Usage(input, output any) *core.Usage { return provider.Usage(count(input), count(output)) }

func count(v any) *int {
	number, _ := v.(json.Number)
	n, err := strconv.ParseInt(number.String(), 10, 32)
	if err != nil || n <= 0 {
		return nil
	}
	i := int(n)
	return &i
}
