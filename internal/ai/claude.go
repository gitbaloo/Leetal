package ai

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

type claude struct {
	client anthropic.Client
	model  string
}

func newClaude(c Config) *claude {
	// Only the key entered in Leetal is used, never one found in the environment.
	opts := []option.RequestOption{option.WithoutEnvironmentDefaults(), option.WithAPIKey(c.Key), option.WithHTTPClient(client)}
	if c.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(c.BaseURL))
	}
	return &claude{client: anthropic.NewClient(opts...), model: c.Model}
}

// These models screen requests and can decline harmless ones. They also support
// having such a request answered by another Claude model instead.
var withFallback = []string{"claude-fable-5-2", "claude-fable-5-1", "claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-5"}

func (c *claude) Models(ctx context.Context) ([]string, error) {
	pages := c.client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{})
	var out []string
	for pages.Next() {
		out = append(out, pages.Current().ID)
	}
	return out, claudeError(pages.Err())
}

func (c *claude) Stream(ctx context.Context, req Request, onText func(string)) (string, error) {
	params := anthropic.BetaMessageNewParams{
		Model:     c.model,
		MaxTokens: 32000,
		System:    []anthropic.BetaTextBlockParam{{Text: req.System}},
	}
	if slices.Contains(withFallback, c.model) {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	for _, m := range req.Messages {
		text := []anthropic.BetaContentBlockParamUnion{anthropic.NewBetaTextBlock(m.Text)}
		if m.Role == Assistant {
			params.Messages = append(params.Messages, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: text}})
		} else {
			params.Messages = append(params.Messages, anthropic.NewBetaUserMessage(text...))
		}
	}

	stream := c.client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	var text strings.Builder
	var stop anthropic.BetaStopReason
	for stream.Next() {
		switch event := stream.Current().AsAny().(type) {
		case anthropic.BetaRawContentBlockDeltaEvent:
			if delta, ok := event.Delta.AsAny().(anthropic.BetaTextDelta); ok {
				text.WriteString(delta.Text)
				onText(delta.Text)
			}
		case anthropic.BetaRawMessageDeltaEvent:
			stop = event.Delta.StopReason
		}
	}
	if err := stream.Err(); err != nil {
		return text.String(), claudeError(err)
	}
	switch {
	case stop == anthropic.BetaStopReasonRefusal:
		return text.String(), errRefused
	case stop == anthropic.BetaStopReasonMaxTokens:
		return text.String(), errCutOff
	case text.Len() == 0:
		return "", errEmpty
	}
	return text.String(), nil
}

func claudeError(err error) error {
	var api *anthropic.Error
	if errors.As(err, &api) {
		return apiError(api.StatusCode, messageIn([]byte(api.RawJSON())))
	}
	return err
}
