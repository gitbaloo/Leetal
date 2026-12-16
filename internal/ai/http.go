package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// web holds what the vendors without an SDK have in common.
type web struct{ client *http.Client }

func (w *web) do(ctx context.Context, method, address string, header http.Header, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, payload)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) && ctx.Err() == nil {
			return nil, errors.New("could not reach the AI service: " + u.Err.Error())
		}
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return nil, apiError(resp.StatusCode, messageIn(b))
	}
	return resp, nil
}

func (w *web) get(ctx context.Context, address string, header http.Header, into any) error {
	resp, err := w.do(ctx, http.MethodGet, address, header, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<24)).Decode(into)
}

// events calls each with the data of every server-sent event.
func (w *web) events(ctx context.Context, address string, header http.Header, body any, each func([]byte) error) error {
	resp, err := w.do(ctx, http.MethodPost, address, header, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	lines := bufio.NewReader(resp.Body)
	var data []byte
	for {
		line, err := lines.ReadBytes('\n')
		line = bytes.TrimRight(line, "\r\n")
		if rest, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(rest, []byte(" "))...)
		}
		if (len(line) == 0 || err != nil) && len(data) > 0 {
			if string(data) == "[DONE]" {
				return nil
			}
			if e := each(data); e != nil {
				return e
			}
			data = nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// messageIn finds the human-readable part of an error body. Vendors differ in
// whether it is at error.message, message, or detail.
func messageIn(body []byte) string {
	var list []json.RawMessage // Gemini sometimes wraps errors in an array
	if json.Unmarshal(body, &list) == nil && len(list) > 0 {
		body = list[0]
	}
	var e struct {
		Error   json.RawMessage `json:"error"`
		Message json.RawMessage `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	var inner struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(e.Error, &inner) == nil && inner.Message != "" {
		return inner.Message
	}
	for _, raw := range []json.RawMessage{e.Error, e.Message, e.Detail} {
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

func bearer(key string) http.Header {
	h := http.Header{}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

type turn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func turns(ms []Message) []turn {
	var out []turn
	for _, m := range ms {
		out = append(out, turn{string(m.Role), m.Text})
	}
	return out
}

// ---- OpenAI, through the Responses API

type responses struct {
	*web
	c    Config
	base string
}

func (o *responses) Models(ctx context.Context) ([]string, error) {
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := o.get(ctx, o.base+"/models", bearer(o.c.Key), &list); err != nil {
		return nil, err
	}
	var out []string
	for _, m := range list.Data {
		if isChatModel(m.ID) {
			out = append(out, m.ID)
		}
	}
	slices.Sort(out)
	slices.Reverse(out) // newest generation first
	return out, nil
}

// isChatModel filters OpenAI's list, which mixes in models for other purposes
// and does not say which is which.
func isChatModel(id string) bool {
	for _, other := range []string{"audio", "realtime", "image", "tts", "transcribe", "embedding", "moderation", "instruct", "search", "live"} {
		if strings.Contains(id, other) {
			return false
		}
	}
	return strings.HasPrefix(id, "gpt-") || strings.HasPrefix(id, "chatgpt-") ||
		len(id) > 1 && id[0] == 'o' && id[1] >= '0' && id[1] <= '9'
}

func (o *responses) Stream(ctx context.Context, req Request, onText func(string)) (string, error) {
	body := map[string]any{
		"model": o.c.Model, "instructions": req.System, "input": turns(req.Messages),
		"stream": true, "store": false,
	}
	var text strings.Builder
	finished := false
	err := o.events(ctx, o.base+"/responses", bearer(o.c.Key), body, func(data []byte) error {
		var e struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Message  string `json:"message"`
			Response struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
				Incomplete struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
		}
		if json.Unmarshal(data, &e) != nil {
			return nil // events of other shapes are of no interest here
		}
		switch e.Type {
		case "response.output_text.delta":
			text.WriteString(e.Delta)
			onText(e.Delta)
		case "response.refusal.delta":
			return errRefused
		case "response.completed":
			finished = true
		case "response.incomplete":
			if e.Response.Incomplete.Reason == "content_filter" {
				return errRefused
			}
			return errCutOff
		case "response.failed":
			return errors.New("the AI service could not finish the reply: " + e.Response.Error.Message)
		case "error":
			return errors.New("the AI service reported a problem: " + e.Message)
		}
		return nil
	})
	return result(text.String(), finished, err)
}

// result settles how a stream ended. A connection that closes without the
// vendor's closing signal lost part of the reply.
func result(text string, finished bool, err error) (string, error) {
	switch {
	case err != nil:
		return text, err
	case !finished:
		return text, errors.New("the connection was lost before the reply was complete")
	case text == "":
		return "", errEmpty
	}
	return text, nil
}

// ---- Mistral and compatible servers, through Chat Completions

type chat struct {
	*web
	c    Config
	base string
}

func (o *chat) Models(ctx context.Context) ([]string, error) {
	type model struct {
		ID           string `json:"id"`
		Capabilities *struct {
			Chat bool `json:"completion_chat"`
		} `json:"capabilities"`
	}
	var raw json.RawMessage
	if err := o.get(ctx, o.base+"/models", bearer(o.c.Key), &raw); err != nil {
		return nil, err
	}
	// Mistral's documentation shows both a bare array and one wrapped in "data".
	var list struct {
		Data []model `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		if err := json.Unmarshal(raw, &list.Data); err != nil {
			return nil, errors.New("the server sent a list of models that Leetal does not understand")
		}
	}
	var out []string
	for _, m := range list.Data {
		if (m.Capabilities == nil || m.Capabilities.Chat) && !slices.Contains(out, m.ID) {
			out = append(out, m.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (o *chat) Stream(ctx context.Context, req Request, onText func(string)) (string, error) {
	messages := append([]turn{{"system", req.System}}, turns(req.Messages)...)
	body := map[string]any{"model": o.c.Model, "messages": messages, "stream": true}
	var text strings.Builder
	finished := false
	err := o.events(ctx, o.base+"/chat/completions", bearer(o.c.Key), body, func(data []byte) error {
		var e struct {
			Choices []struct {
				Delta struct {
					Content json.RawMessage `json:"content"`
				} `json:"delta"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal(data, &e) != nil || len(e.Choices) == 0 {
			if m := messageIn(data); m != "" {
				return errors.New("the AI service reported a problem: " + m)
			}
			return nil
		}
		if s := contentText(e.Choices[0].Delta.Content); s != "" {
			text.WriteString(s)
			onText(s)
		}
		switch e.Choices[0].Finish {
		case "":
		case "length", "model_length":
			return errCutOff
		case "content_filter":
			return errRefused
		case "error":
			return errors.New("the AI service could not finish the reply")
		default:
			finished = true
		}
		return nil
	})
	return result(text.String(), finished, err)
}

// contentText reads a delta that is either a string or, for reasoning models, a
// list of typed parts of which only the text parts are meant to be shown.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	for _, p := range parts {
		if p.Type == "text" {
			s += p.Text
		}
	}
	return s
}

// ---- Gemini

type gemini struct {
	*web
	c    Config
	base string
}

func (g *gemini) header() http.Header { return http.Header{"X-Goog-Api-Key": {g.c.Key}} }

func (g *gemini) Models(ctx context.Context) ([]string, error) {
	var out []string
	for page := ""; ; {
		var list struct {
			Models []struct {
				Name    string   `json:"name"`
				Methods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		address := g.base + "/models?pageSize=200"
		if page != "" {
			address += "&pageToken=" + url.QueryEscape(page)
		}
		if err := g.get(ctx, address, g.header(), &list); err != nil {
			return nil, err
		}
		for _, m := range list.Models {
			id := strings.TrimPrefix(m.Name, "models/")
			other := strings.Contains(id, "image") || strings.Contains(id, "tts") || strings.Contains(id, "embedding")
			if slices.Contains(m.Methods, "generateContent") && !other {
				out = append(out, id)
			}
		}
		if list.Next == "" || list.Next == page {
			return out, nil
		}
		page = list.Next
	}
}

func (g *gemini) Stream(ctx context.Context, req Request, onText func(string)) (string, error) {
	type part struct {
		Text    string `json:"text"`
		Thought bool   `json:"thought,omitempty"`
	}
	type content struct {
		Role  string `json:"role,omitempty"`
		Parts []part `json:"parts"`
	}
	var contents []content
	for _, m := range req.Messages {
		role := "user"
		if m.Role == Assistant {
			role = "model"
		}
		contents = append(contents, content{role, []part{{Text: m.Text}}})
	}
	body := map[string]any{"systemInstruction": content{Parts: []part{{Text: req.System}}}, "contents": contents}
	var text strings.Builder
	finished := false
	address := g.base + "/models/" + url.PathEscape(g.c.Model) + ":streamGenerateContent?alt=sse"
	err := g.events(ctx, address, g.header(), body, func(data []byte) error {
		var e struct {
			Candidates []struct {
				Content content `json:"content"`
				Finish  string  `json:"finishReason"`
			} `json:"candidates"`
			Feedback struct {
				Block string `json:"blockReason"`
			} `json:"promptFeedback"`
		}
		if json.Unmarshal(data, &e) != nil {
			return nil
		}
		if e.Feedback.Block != "" {
			return errRefused
		}
		if len(e.Candidates) == 0 {
			if m := messageIn(data); m != "" {
				return errors.New("the AI service reported a problem: " + m)
			}
			return nil
		}
		for _, p := range e.Candidates[0].Content.Parts {
			if p.Text != "" && !p.Thought {
				text.WriteString(p.Text)
				onText(p.Text)
			}
		}
		switch e.Candidates[0].Finish {
		case "":
		case "STOP":
			finished = true
		case "MAX_TOKENS":
			return errCutOff
		default:
			return errRefused
		}
		return nil
	})
	return result(text.String(), finished, err)
}
