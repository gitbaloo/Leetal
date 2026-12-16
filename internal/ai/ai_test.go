package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// server imitates each vendor's API closely enough to check that requests are
// well-formed and replies are understood.
type server struct {
	*httptest.Server
	path, auth string
	body       map[string]any
	status     int
	reply      string
}

func fake(t *testing.T, status int, reply string) *server {
	t.Helper()
	s := &server{status: status, reply: reply}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.path = r.URL.Path
		s.auth = r.Header.Get("Authorization") + r.Header.Get("X-Api-Key") + r.Header.Get("X-Goog-Api-Key")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &s.body)
		if strings.HasPrefix(s.reply, "data:") || strings.HasPrefix(s.reply, "event:") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(s.status)
		_, _ = io.WriteString(w, s.reply)
	}))
	t.Cleanup(s.Close)
	return s
}

func claudeEvents(stop string) string {
	return `event: message_start
data: {"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hel"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"` + stop + `","stop_sequence":null},"usage":{"output_tokens":5}}

event: message_stop
data: {"type":"message_stop"}

`
}

var replies = map[Kind]struct{ path, good, refused, cut string }{
	Claude: {"/v1/messages", claudeEvents("end_turn"), claudeEvents("refusal"), claudeEvents("max_tokens")},
	OpenAI: {"/responses",
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hel\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"lo\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n",
		"data: {\"type\":\"response.refusal.delta\",\"delta\":\"no\"}\n\n",
		"data: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n"},
	Mistral: {"/chat/completions",
		"data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"thinking\",\"thinking\":[]}]}}]}\r\n\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\r\n\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}]}\r\n\r\ndata: [DONE]\r\n\r\n",
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n",
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n"},
	Gemini: {"/models/some-model:streamGenerateContent",
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hmm\",\"thought\":true},{\"text\":\"Hel\"}]}}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}]}\n\n",
		"data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}\n\n",
		"data: {\"candidates\":[{\"content\":{\"parts\":[]},\"finishReason\":\"MAX_TOKENS\"}]}\n\n"},
}

func ask(t *testing.T, kind Kind, s *server) (string, []string, error) {
	t.Helper()
	p, err := New(Config{Kind: kind, Key: "secret", Model: "some-model", BaseURL: s.URL})
	if err != nil {
		t.Fatal(err)
	}
	var pieces []string
	text, err := p.Stream(context.Background(), Request{
		System:   "Be kind.",
		Messages: []Message{{User, "Hi"}, {Assistant, "Yes?"}, {User, "Hello?"}},
	}, func(s string) { pieces = append(pieces, s) })
	return text, pieces, err
}

func TestStream(t *testing.T) {
	for kind, r := range replies {
		t.Run(string(kind), func(t *testing.T) {
			s := fake(t, 200, r.good)
			text, pieces, err := ask(t, kind, s)
			if err != nil || text != "Hello" || !slices.Equal(pieces, []string{"Hel", "lo"}) {
				t.Fatalf("text %q, pieces %q, error %v", text, pieces, err)
			}
			if s.path != r.path || !strings.Contains(s.auth, "secret") {
				t.Errorf("path %q, auth %q", s.path, s.auth)
			}
			sent, _ := json.Marshal(s.body)
			for _, want := range []string{"Be kind.", "Yes?", "Hello?"} {
				if !strings.Contains(string(sent), want) {
					t.Errorf("request lacks %q: %s", want, sent)
				}
			}
		})
	}
}

func TestEndings(t *testing.T) {
	for kind, r := range replies {
		t.Run(string(kind), func(t *testing.T) {
			if _, _, err := ask(t, kind, fake(t, 200, r.refused)); !errors.Is(err, errRefused) {
				t.Errorf("refusal gave %v", err)
			}
			if _, _, err := ask(t, kind, fake(t, 200, r.cut)); !errors.Is(err, errCutOff) {
				t.Errorf("cut off gave %v", err)
			}
			_, _, err := ask(t, kind, fake(t, 401, `{"error":{"type":"authentication_error","message":"bad key"}}`))
			if err == nil || !strings.Contains(err.Error(), "not accepted: bad key") {
				t.Errorf("401 gave %v", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Error("the error message contains the API key")
			}
		})
	}
}

func TestLostConnection(t *testing.T) {
	for _, kind := range []Kind{OpenAI, Gemini, Mistral} {
		half, _, _ := strings.Cut(replies[kind].good, "lo\"")
		half = half[:strings.LastIndex(half, "data:")]
		if text, _, err := ask(t, kind, fake(t, 200, half)); err == nil || text != "Hel" {
			t.Errorf("%s: text %q, error %v", kind, text, err)
		}
	}
}

func TestModels(t *testing.T) {
	for kind, c := range map[Kind]struct{ reply, want string }{
		Claude:  {`{"data":[{"type":"model","id":"claude-opus-5-5"}],"has_more":false}`, "claude-opus-5-5"},
		OpenAI:  {`{"data":[{"id":"gpt-5"},{"id":"gpt-6"},{"id":"gpt-6-image"},{"id":"whisper-1"},{"id":"o3"}]}`, "o3 gpt-6 gpt-5"},
		Gemini:  {`{"models":[{"name":"models/g1","supportedGenerationMethods":["generateContent"]},{"name":"models/e1","supportedGenerationMethods":["embedContent"]}]}`, "g1"},
		Mistral: {`{"data":[{"id":"m1","capabilities":{"completion_chat":true}},{"id":"ocr","capabilities":{"completion_chat":false}}]}`, "m1"},
		Custom:  {`[{"id":"llama"}]`, "llama"},
	} {
		p, err := New(Config{Kind: kind, Key: "k", BaseURL: fake(t, 200, c.reply).URL})
		if err != nil {
			t.Fatal(err)
		}
		got, err := p.Models(context.Background())
		if err != nil || strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, %v; want %q", kind, got, err, c.want)
		}
	}
}

func TestClaudeFallbackOnlyWhereSupported(t *testing.T) {
	for model, want := range map[string]bool{"claude-opus-5-5": true, "claude-haiku-5-5": false} {
		s := fake(t, 200, claudeEvents("end_turn"))
		p, _ := New(Config{Kind: Claude, Key: "k", Model: model, BaseURL: s.URL})
		if _, err := p.Stream(context.Background(), Request{Messages: []Message{{User, "x"}}}, func(string) {}); err != nil {
			t.Fatal(err)
		}
		if got := s.body["fallbacks"] == "default"; got != want {
			t.Errorf("%s: fallbacks sent = %v, want %v (body %v)", model, got, want, s.body)
		}
	}
}

func TestConfigChecks(t *testing.T) {
	for name, c := range map[string]Config{
		"no key":             {Kind: Claude},
		"no address":         {Kind: Custom},
		"bad address":        {Kind: Custom, BaseURL: "localhost:1"},
		"key in the clear":   {Kind: Custom, Key: "k", BaseURL: "http://example.com/v1"},
		"unknown":            {Kind: "x", Key: "k"},
		"file address":       {Kind: Custom, BaseURL: "file:///etc/passwd"},
		"claude in the open": {Kind: Claude, Key: "k", BaseURL: "http://example.com"},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := New(Config{Kind: Custom, BaseURL: "http://localhost:11434/v1"}); err != nil {
		t.Error(err)
	}
}

func TestKeys(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	keyring.MockInit()
	k := NewKeys()
	if from, err := k.Set(Claude, "abc"); from != FromKeychain || err != nil {
		t.Fatal(from, err)
	}
	if key, from := NewKeys().Get(Claude); key != "abc" || from != FromKeychain {
		t.Errorf("got %q from %v", key, from)
	}
	if _, err := k.Set(Claude, ""); err != nil {
		t.Fatal(err)
	}
	if _, from := k.Get(Claude); from != NoKey {
		t.Error("the key is still there after removing it")
	}
	t.Setenv("ANTHROPIC_API_KEY", "env")
	if key, from := k.Get(Claude); key != "env" || from != FromEnvironment {
		t.Errorf("got %q from %v", key, from)
	}

	keyring.MockInitWithError(errors.New("no keychain"))
	k = NewKeys()
	if from, err := k.Set(OpenAI, "xyz"); from != FromMemory || err != nil {
		t.Fatal(from, err)
	}
	if key, _ := k.Get(OpenAI); key != "xyz" {
		t.Errorf("got %q", key)
	}
}
