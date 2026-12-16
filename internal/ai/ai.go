// Package ai talks to language models from several vendors through one small
// interface. Nothing in it knows about lessons; see package tutor for that.
package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Kind identifies a vendor.
type Kind string

const (
	Claude  Kind = "anthropic"
	OpenAI  Kind = "openai"
	Gemini  Kind = "gemini"
	Mistral Kind = "mistral"
	// Custom is any server that speaks OpenAI's Chat Completions protocol, such
	// as Ollama, LM Studio or OpenRouter.
	Custom Kind = "custom"
)

// Vendor describes a Kind for the settings page.
type Vendor struct {
	Kind Kind
	Name string
	// Suggested is used until the learner picks a model. The full list always
	// comes from the vendor, because model names change often.
	Suggested string
	KeysURL   string
	// EnvKey is the environment variable that vendor's own tools read.
	EnvKey string
}

// Vendors lists every supported vendor in display order.
var Vendors = []Vendor{
	{Claude, "Claude (Anthropic)", "claude-opus-5-5", "https://platform.claude.com/settings/keys", "ANTHROPIC_API_KEY"},
	{OpenAI, "ChatGPT (OpenAI)", "gpt-6.2-sol", "https://platform.openai.com/api-keys", "OPENAI_API_KEY"},
	{Gemini, "Gemini (Google)", "gemini-flash-latest", "https://aistudio.google.com/apikey", "GEMINI_API_KEY"},
	{Mistral, "Mistral", "mistral-large-latest", "https://console.mistral.ai/api-keys", "MISTRAL_API_KEY"},
	{Custom, "Other (OpenAI-compatible)", "", "", ""},
}

// VendorOf returns the description of a Kind.
func VendorOf(k Kind) Vendor {
	for _, v := range Vendors {
		if v.Kind == k {
			return v
		}
	}
	return Vendors[0]
}

// Config selects a vendor, an account and a model.
type Config struct {
	Kind    Kind
	Key     string
	Model   string
	BaseURL string // replaces the vendor's address; required for Custom
}

// Role says who wrote a Message.
type Role string

const (
	User      Role = "user"
	Assistant Role = "assistant"
)

// Message is one turn of a conversation.
type Message struct {
	Role Role
	Text string
}

// Request asks for the next turn of a conversation.
type Request struct {
	System   string
	Messages []Message
}

// Provider is a connection to one vendor.
type Provider interface {
	// Models lists the models the account can chat with.
	Models(ctx context.Context) ([]string, error)
	// Stream calls onText with each piece of the reply as it arrives and returns
	// the whole reply. On error the text received so far is returned as well.
	Stream(ctx context.Context, req Request, onText func(string)) (string, error)
}

// ErrNoKey means the learner has not entered an API key yet.
var ErrNoKey = errors.New("no API key has been set")

// New connects to a vendor.
func New(c Config) (Provider, error) {
	if c.Key == "" && c.Kind != Custom { // local servers usually need no key
		return nil, ErrNoKey
	}
	if c.BaseURL != "" {
		if err := checkURL(c.BaseURL, c.Key != ""); err != nil {
			return nil, err
		}
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Model == "" {
		c.Model = VendorOf(c.Kind).Suggested
	}
	web := &web{client: client}
	switch c.Kind {
	case Claude:
		return newClaude(c), nil
	case OpenAI:
		return &responses{web, c, or(c.BaseURL, "https://api.openai.com/v1")}, nil
	case Gemini:
		return &gemini{web, c, or(c.BaseURL, "https://generativelanguage.googleapis.com/v1beta")}, nil
	case Mistral:
		return &chat{web, c, or(c.BaseURL, "https://api.mistral.ai/v1")}, nil
	case Custom:
		if c.BaseURL == "" {
			return nil, errors.New("enter the address of the server, for example http://localhost:11434/v1")
		}
		return &chat{web, c, c.BaseURL}, nil
	}
	return nil, fmt.Errorf("unknown AI provider %q", c.Kind)
}

// checkURL refuses to send a key in the clear to another computer.
func checkURL(raw string, hasKey bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("the server address must start with http:// or https://")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme == "http" && hasKey && !local {
		return errors.New("use https:// for this server, otherwise your API key is sent unprotected")
	}
	return nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// There is no overall timeout because replies stream for as long as they need;
// the learner can stop one at any time. Waiting for the first byte is limited.
var client = &http.Client{Transport: func() http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 3 * time.Minute
	return t
}()}

// apiError turns a vendor's HTTP error into something a learner can act on.
func apiError(status int, detail string) error {
	detail = strings.TrimSpace(detail)
	if r := []rune(detail); len(r) > 300 {
		detail = string(r[:300]) + "…"
	}
	var text string
	switch {
	case status == 401 || status == 403:
		text = "the API key was not accepted"
	case status == 404:
		text = "the model or address was not found; pick another model in Settings"
	case status == 429:
		text = "the account is out of credit or sending too many requests; try again in a moment"
	case status >= 500:
		text = "the AI service has a problem right now; try again in a moment"
	default:
		text = fmt.Sprintf("the AI service refused the request (%d)", status)
	}
	if detail != "" {
		text += ": " + detail
	}
	return errors.New(text)
}

var (
	errCutOff  = errors.New("the reply was cut off because it became too long")
	errRefused = errors.New("the model declined to answer this; try asking in another way")
	errEmpty   = errors.New("the model sent an empty reply; try again")
)
