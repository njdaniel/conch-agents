package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/njdaniel/conch-agents/core"
)

// ChatAgent is the simplest Agent: it puts the message and its context in the
// prompt, asks the model once and answers with what it says.
type ChatAgent struct {
	Prompt *core.Prompt
	Model  *Model
	// OutputTokens must be above zero. Temperature is from 0 to 2, but OpenAI's
	// reasoning models accept only 1.
	OutputTokens int
	Temperature  float64
}

var _ core.Agent = ChatAgent{}

const lengthNote = "\n\n[I reached my length limit, so this answer is incomplete.]"

func (a ChatAgent) Handle(ctx context.Context, in core.Invocation) (core.Result, error) {
	if a.Prompt == nil || a.Model == nil {
		return core.Result{}, MissingPart
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:]) // it never fails: the program would end instead
	tag := hex.EncodeToString(nonce[:])
	r, err := a.Prompt.Build(core.PromptInput{
		Nonce:      tag,
		Asker:      in.Trigger.Author,
		Invocation: in,
	})
	if err != nil {
		return core.Result{}, err
	}
	r.MaxOutputTokens, r.Temperature = a.OutputTokens, a.Temperature
	answer, err := a.Model.Chat(ctx, r)
	if err != nil {
		return core.Result{}, err
	}
	answer.Text = core.RemoveNonce(answer.Text, tag)
	if strings.TrimSpace(answer.Text) == "" {
		return core.Result{}, nil
	}
	if answer.Stop == core.StopLength {
		answer.Text += lengthNote
	}
	return core.Result{Reply: &core.Reply{Text: answer.Text}}, nil
}
