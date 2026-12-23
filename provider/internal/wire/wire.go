// Package wire holds what the model adapters share: checking a request before
// it is sent, and reading an answer that nobody vouches for.
package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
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
		_, tag, _ := strings.Cut(name[strings.LastIndex(name, "/")+1:], ":")
		tag = strings.ToLower(tag)
		if tag == "cloud" || strings.HasSuffix(tag, ":cloud") || strings.HasSuffix(tag, "-cloud") {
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
// ignores the case of keys and replaces invalid UTF-8 bytes. Two readers of such
// an answer could disagree about what it says. An escape for half a character,
// such as "\ud800", is valid JSON and is read as U+FFFD.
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

// markup finds the tags with which models mark private reasoning and tool calls.
// A server that knows its model removes them. In their place it would be the
// reasoning itself that gets posted. The forms are:
//
//   - <think>, </thinking>, <think type="a">, <seed:think>, <tool_call>
//   - <_start_think>
//   - <|channel>, <channel|>, <|START_THINKING|>, and DeepSeek's wide bars
//   - ◁think▷
//   - [THINK], [TOOL_CALLS], only in capitals because [think] can be a link
var markup = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`</?(?:[a-z]+:)?(?:think|thinking|thought|thoughts|reasoning|tool_calls?|function_calls?)(?:[\s/][^<>]*)?(?:>|$)`,
	`</?_(?:start|end)_think(?:ing)?>`,
	`<[|\x{ff5c}]` + controlName + `[|\x{ff5c}]?>`,
	`<` + controlName + `[|\x{ff5c}]>`,
	`\x{25c1}/?think(?:ing)?\x{25b7}`,
	`(?-i:\[/?(?:THINK|TOOL_CALLS?)\])`,
}, "|"))

const controlName = `[\w\x{2581}]*(?:channel|think|thought|reasoning|tool|action|python_tag)[\w\x{2581}]*`

// opening matches the plainest opening tags, such as <think>.
var opening = regexp.MustCompile(`(?i)^<[a-z][a-z:_]*>$`)

// hasMarkup allows only a plain opening tag directly between two backticks or
// quotes, which is how people write about one. A closing tag is never allowed:
// some servers leave out the opening one, so everything before it may be
// reasoning, whatever surrounds it. A tag in plain prose or a code block is
// refused too: it can't be told from a real one, and losing an answer is better
// than posting what the model meant to keep to itself.
func hasMarkup(text string) bool {
	for _, at := range markup.FindAllStringIndex(text, -1) {
		quoted := at[0] > 0 && at[1] < len(text) && text[at[0]-1] == text[at[1]] && strings.IndexByte("`\"'", text[at[1]]) >= 0
		if !quoted || !opening.MatchString(text[at[0]:at[1]]) {
			return true
		}
	}
	return false
}

// Text returns a message's text. It fails if there is none, if the message asks
// for a tool, since none was offered, or if the text holds unseparated reasoning
// or tool calls. Separate reasoning fields are never read.
func Text(message Object) (string, error) {
	text, ok := message["content"].(string)
	if role := message["role"]; !ok || strings.TrimSpace(text) == "" || (role != nil && role != "assistant") {
		return "", Fail(core.ProviderBadResponse)
	}
	if calls, ok := message["tool_calls"].([]any); message["function_call"] != nil ||
		len(calls) > 0 || (!ok && message["tool_calls"] != nil) {
		return "", Fail(core.ProviderBadResponse)
	}
	if hasMarkup(text) {
		return "", Fail(core.ProviderBadResponse)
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

// Usage returns nil, meaning unknown, unless both values are whole numbers from
// 1 to 2147483647. It doesn't compare them with the text or the output limit, so
// a server that ignores the limit, or counts wrongly, isn't noticed here. Zero counts as unknown, because servers write it, or leave the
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
