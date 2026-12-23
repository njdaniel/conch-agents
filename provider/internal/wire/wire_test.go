package wire

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/njdaniel/conch-agents/core"
	"github.com/njdaniel/conch-agents/provider"
)

func TestParse(t *testing.T) {
	nested := func(n int) string {
		return `{"a":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}`
	}
	for _, tc := range []struct {
		name, in string
		ok       bool
	}{
		{"plain", `{"a":{"b":[1,"x",null,true]},"c":{"b":2}}`, true},
		{"keys that differ by case", `{"a":1,"A":2}`, true},
		{"deepest allowed", nested(maxDepth - 1), true},
		{"too deep", nested(maxDepth), false},
		{"far too deep", nested(9000), false},
		{"repeated key", `{"a":1,"a":2}`, false},
		{"repeated key, escaped", `{"a":1,"\u0061":2}`, false},
		{"repeated key below", `{"x":[{"a":1,"a":1}]}`, false},
		{"invalid UTF-8", "{\"a\":\"\xff\"}", false},
		{"trailing data", `{"a":1}{"a":2}`, false},
		{"trailing garbage", `{"a":1}]`, false},
		{"unfinished", `{"a":1`, false},
		{"list", `[1]`, false},
		{"text", `"a"`, false},
		{"null", `null`, false},
		{"empty", ``, false},
	} {
		if _, ok := parse([]byte(tc.in)); ok != tc.ok {
			t.Errorf("%s: got %v", tc.name, ok)
		}
	}
	if o, _ := parse([]byte(`{"Content":"x"}`)); o["content"] != nil {
		t.Error("a key was matched without regard to case")
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{`{"a":[{"b":1}]}`, `{"a":1,"a":2}`, `{}{}`, `{"a":1]`, "{\"\xff\":1}"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		o, ok := parse(b)
		if ok && (!json.Valid(b) || o == nil) {
			t.Errorf("accepted %q", b)
		}
		_, _ = Text(o)
		_ = Usage(o["a"], o["b"])
	})
}

func TestText(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{`{"role":"assistant","content":"hi"}`, true},
		{`{"content":"hi","tool_calls":[],"function_call":null}`, true},
		{`{"content":"hi","tool_calls":null,"thinking":"x","reasoning":"x","reasoning_content":"x"}`, true},
		{`{"content":"I think <b>so</b>"}`, true},
		{`{"role":"user","content":"hi"}`, false},
		{`{"role":1,"content":"hi"}`, false},
		{`{}`, false},
		{`{"content":null}`, false},
		{`{"content":""}`, false},
		{`{"content":" \n\t"}`, false},
		{`{"content":["hi"]}`, false},
		{`{"content":[{"type":"text","text":"hi"}]}`, false},
		{`{"content":"","thinking":"secret"}`, false},
		{`{"content":null,"reasoning_content":"secret"}`, false},
		{`{"content":"hi","tool_calls":[{"function":{"name":"rm"}}]}`, false},
		{`{"content":"hi","tool_calls":{"name":"rm"}}`, false},
		{`{"content":"hi","tool_calls":"rm"}`, false},
		{`{"content":"hi","function_call":{"name":"rm"}}`, false},
		{`{"content":"<think>secret</think>hi"}`, false},
		{`{"content":"secret</think>hi"}`, false},
		{`{"content":"<THINK>secret"}`, false},
		{`{"content":"[THINK]secret[/THINK]hi"}`, false},
		{`{"content":"<|channel|>analysis secret"}`, false},
	} {
		o, ok := parse([]byte(tc.in))
		if !ok {
			t.Fatal(tc.in)
		}
		text, err := Text(o)
		if (err == nil) != tc.ok || (!tc.ok && (text != "" || !errors.Is(err, core.ProviderBadResponse))) {
			t.Errorf("%s: got %q, %v", tc.in, text, err)
		}
	}
}

func TestMarkup(t *testing.T) {
	for _, tag := range []string{
		"<think>", "</think>", "<think >", `<think type="a">`, "<Thinking>", "<thought>", "</thought>", "<reasoning>",
		"<seed:think>", "</seed:think>", "<tool_call>", "</tool_calls>", "<function_call>",
		"<_start_think>", "<_end_think>",
		"<|channel>", "<channel|>", "<|channel|>", "<|START_THINKING|>", "<|END_THINKING|>", "<|begin_of_thought|>",
		"<|python_tag|>", "<|START_ACTION|>", "<\uff5ctool\u2581calls\u2581begin\uff5c>",
		"\u25c1think\u25b7", "\u25c1/think\u25b7", "[THINK]", "[/THINK]", "[TOOL_CALLS]",
	} {
		for _, text := range []string{tag + "secret", "secret" + tag + "hi", "Sure.\n" + tag + "\n", "`" + tag + " x`", "`" + tag, "`" + tag + "'", "`" + tag + "` and " + tag} {
			if !hasMarkup(text) {
				t.Errorf("missed %q", text)
			}
		}
		// Only a plain opening tag may be written about.
		plain := slices.Contains([]string{"<think>", "<Thinking>", "<thought>", "<reasoning>", "<seed:think>", "<tool_call>", "<function_call>"}, tag)
		for _, text := range []string{"The `" + tag + "` tag is special.", `I'll say "yes"` + tag + `"Yes" it is.`} {
			if hasMarkup(text) == plain {
				t.Errorf("%q: refused is %v", text, !plain)
			}
		}
	}
	if !hasMarkup("hello <think") {
		t.Error("missed a tag that was cut off")
	}
	for _, text := range []string{
		"I think <b>so</b>, on reasoning.", "a < think", "x <thoughtful> y", "<thinker>", "[think](https://example.com)", "[tool_calls]",
		"f <| channel", "a <| b |> c", "<|x|>", "<reason>", "std::vector<action>", "Map<Channel, Tool>", "if a <tool || b> c",
	} {
		if hasMarkup(text) {
			t.Errorf("refused %q", text)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{`1`, true}, {`2147483647`, true},
		{`null`, false}, {`0`, false}, {`-0`, false}, {`-1`, false}, {`1.5`, false}, {`3.0`, false}, {`1e3`, false},
		{`2147483648`, false}, {`99999999999999999999999`, false}, {`"3"`, false}, {`true`, false}, {`[3]`, false}, {`{}`, false},
	} {
		o, ok := parse([]byte(`{"n":` + tc.in + `,"good":7}`))
		if !ok {
			t.Fatal(tc.in)
		}
		for i, u := range []*core.Usage{Usage(o["n"], o["good"]), Usage(o["good"], o["n"])} {
			if (u != nil) != tc.ok {
				t.Errorf("%s in place %d: got %+v", tc.in, i, u)
			}
		}
	}
	if Usage(nil, nil) != nil {
		t.Error("missing counts aren't unknown")
	}
}

func TestCheckModel(t *testing.T) {
	const local, hosted = core.HostingLocal, core.HostingHosted
	for _, tc := range []struct {
		name string
		h    core.Hosting
		want error
	}{
		{"llama3.1:8b", local, nil},
		{"hf.co/Org/Model-GGUF:Q4_K_M", local, nil},
		{"@cf/meta/llama", hosted, nil},
		{"cloud", local, nil}, // a name, not a tag
		{"my-cloud", local, nil},
		{"gpt-oss:120b-cloud", hosted, nil},
		{"gpt-oss:120b-cloud", local, provider.NotLocal},
		{"gpt-oss:Cloud", local, provider.NotLocal},
		{"gpt-oss:cloud", 0, provider.NotLocal},
		{"gpt-oss:x:cloud", local, provider.NotLocal},
		{"host:5000/ns/my-cloud", local, nil}, // a port, not a tag
		{"host:5000/ns/m:cloud", local, provider.NotLocal},
		{"", local, provider.InvalidModel},
		{"a b", local, provider.InvalidModel},
		{"a\nb", local, provider.InvalidModel},
		{"a\"b", local, provider.InvalidModel},
		{"mod\u00e9l", local, provider.InvalidModel},
		{"a\u202eb", local, provider.InvalidModel},
		{strings.Repeat("a", maxModel), local, nil},
		{strings.Repeat("a", maxModel+1), local, provider.InvalidModel},
	} {
		if err := CheckModel(tc.name, tc.h); err != tc.want {
			t.Errorf("%q, %v: got %v, want %v", tc.name, tc.h, err, tc.want)
		}
	}
}

func TestMessages(t *testing.T) {
	good := core.ChatRequest{
		System:          "s",
		Messages:        []core.ChatMessage{{Role: core.RoleUser, Text: "u"}, {Role: core.RoleAssistant, Text: "a"}},
		MaxOutputTokens: 1,
	}
	got, err := Messages(good)
	if err != nil || len(got) != 3 || got[0] != (Message{"system", "s"}) || got[1] != (Message{"user", "u"}) || got[2] != (Message{"assistant", "a"}) {
		t.Errorf("got %v, %v", got, err)
	}
	for name, change := range map[string]func(*core.ChatRequest){
		"no output limit":       func(r *core.ChatRequest) { r.MaxOutputTokens = 0 },
		"negative output limit": func(r *core.ChatRequest) { r.MaxOutputTokens = -1 },
		"no messages":           func(r *core.ChatRequest) { r.Messages = nil },
		"unknown role":          func(r *core.ChatRequest) { r.Messages = []core.ChatMessage{{Text: "u"}} },
		"NaN":                   func(r *core.ChatRequest) { r.Temperature = math.NaN() },
		"negative temperature":  func(r *core.ChatRequest) { r.Temperature = -0.1 },
		"high temperature":      func(r *core.ChatRequest) { r.Temperature = 2.1 },
	} {
		r := good
		change(&r)
		if _, err := Messages(r); !errors.Is(err, core.ProviderRefused) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
