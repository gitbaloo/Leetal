// Package runner executes learners' Python and C# programs in a separate,
// restricted process and records what they do.
package runner

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gitbaloo/Leetal/internal/trace"
)

//go:embed python/tracer.py
var pythonTracer []byte

//go:embed csharp/host.cs
var csharpHost []byte

// Language is a programming language the sandbox can run.
type Language string

const (
	Python Language = "python"
	CSharp Language = "csharp"
)

// Languages lists the supported languages in display order.
var Languages = []Language{Python, CSharp}

// Name is the language's display name.
func (l Language) Name() string {
	if l == CSharp {
		return "C#"
	}
	return "Python"
}

// ByName is the inverse of Name.
func ByName(name string) Language {
	if name == CSharp.Name() {
		return CSharp
	}
	return Python
}

const (
	// MaxSteps is how many steps are recorded before a run is cut off.
	MaxSteps = 2000
	// TimeLimit is how long a program may run.
	TimeLimit = 10 * time.Second

	maxReply = 128 << 20
)

// Case is one test: both sides are expressions in the language being tested.
type Case struct {
	Call string `json:"call" yaml:"call"`
	Want string `json:"want" yaml:"want"`
}

// Status describes whether a language can be used on this computer.
type Status struct {
	Ready   bool
	Version string
	Problem string
}

// tool is an installed interpreter or SDK, ready to be started.
type tool struct {
	version string
	command []string // the request file is appended
	needs   []string // directories the sandbox must be able to read
}

// Runner runs programs. It is safe for concurrent use.
type Runner struct {
	cache string
	limit time.Duration

	mu    sync.Mutex
	tools map[Language]*tool

	boxOnce sync.Once
	box     string
}

// New returns a Runner that keeps its helper programs in cacheDir.
func New(cacheDir string) *Runner {
	return &Runner{cache: cacheDir, limit: TimeLimit, tools: map[Language]*tool{}}
}

// Status checks that a language is installed, preparing it for use if so.
func (r *Runner) Status(ctx context.Context, lang Language) Status {
	t, err := r.tool(ctx, lang)
	if err != nil {
		return Status{Problem: err.Error()}
	}
	return Status{Ready: true, Version: t.version}
}

// Trace runs code and records every step. If call is not empty it is a statement
// that is executed after the program itself, such as "result = solve([1, 2])".
func (r *Runner) Trace(ctx context.Context, lang Language, code, call string) (*trace.Trace, error) {
	out := &trace.Trace{}
	var printed strings.Builder
	end, err := r.run(ctx, lang, request{Mode: "trace", Code: code, Call: call, MaxSteps: MaxSteps}, func(rec *record) {
		switch rec.Kind {
		case "step":
			printed.WriteString(rec.Out)
			rec.Step.Output = printed.String()
			out.Steps = append(out.Steps, rec.Step)
		case "output":
			printed.WriteString(rec.Out)
		case "problem":
			out.Problems = append(out.Problems, rec.problem())
		case "notice":
			out.Notice = rec.Message
		case "limit":
			out.Notice = fmt.Sprintf("Stopped after %d steps. Try a smaller input, or check that every loop ends.", MaxSteps)
		}
	})
	if err != nil {
		return nil, err
	}
	out.Output = printed.String()
	if end.timedOut {
		out.Notice = fmt.Sprintf("Stopped after %.0f seconds. These are the steps up to that point.", r.limit.Seconds())
		if len(out.Steps) == 0 {
			out.Notice = ""
			out.Problems = append(out.Problems, trace.Problem{Message: end.describe(r.limit)})
		}
	} else if end.crash != "" && len(out.Problems) == 0 {
		out.Problems = append(out.Problems, trace.Problem{Message: end.crash})
	}
	return out, nil
}

// Check runs code and then evaluates each test case against it.
func (r *Runner) Check(ctx context.Context, lang Language, code string, cases []Case) (*trace.Report, error) {
	out := &trace.Report{}
	end, err := r.run(ctx, lang, request{Mode: "check", Code: code, Cases: cases}, func(rec *record) {
		switch rec.Kind {
		case "case":
			out.Cases = append(out.Cases, trace.CaseResult{
				Index: rec.Index, Pass: rec.OK, Got: rec.Got, Want: rec.Want, Error: rec.Err, Output: rec.Out,
			})
		case "problem":
			out.Problems = append(out.Problems, rec.problem())
		}
	})
	if err != nil {
		return nil, err
	}
	// A hang or crash happened in the first test that did not report back.
	if msg := end.describe(r.limit); msg != "" && len(out.Problems) == 0 {
		if n := len(out.Cases); n < len(cases) {
			out.Cases = append(out.Cases, trace.CaseResult{Index: n, Want: cases[n].Want, Error: msg})
		} else {
			out.Problems = append(out.Problems, trace.Problem{Message: msg})
		}
	}
	return out, nil
}

type request struct {
	Mode     string `json:"mode"`
	Code     string `json:"code"`
	Call     string `json:"call"`
	Cases    []Case `json:"cases"`
	MaxSteps int    `json:"maxSteps"`
}

// record is one line of helper output; see package trace for the step fields.
type record struct {
	Kind string `json:"k"`
	trace.Step
	Message string `json:"msg"`
	Out     string `json:"out"`
	Index   int    `json:"i"`
	OK      bool   `json:"ok"`
	Got     string `json:"got"`
	Want    string `json:"want"`
	Err     string `json:"err"`
}

func (r *record) problem() trace.Problem {
	return trace.Problem{Line: r.Line, Message: r.Message}
}

// ending says how the helper process finished when it was not cleanly.
type ending struct {
	timedOut bool
	crash    string
}

func (e ending) describe(limit time.Duration) string {
	if e.timedOut {
		return fmt.Sprintf("Still running after %.0f seconds, so it was stopped. Is there a loop that never ends?", limit.Seconds())
	}
	return e.crash
}

func (r *Runner) run(ctx context.Context, lang Language, req request, each func(*record)) (ending, error) {
	t, err := r.tool(ctx, lang)
	if err != nil {
		return ending{}, err
	}
	dir, err := os.MkdirTemp("", "leetal-")
	if err != nil {
		return ending{}, err
	}
	defer os.RemoveAll(dir)
	body, err := json.Marshal(req)
	if err != nil {
		return ending{}, err
	}
	file := filepath.Join(dir, "request.json")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		return ending{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, r.limit)
	defer cancel()
	args := append(append([]string{}, t.command...), file)
	if box := r.sandbox(); box != "" {
		args = append(boxArgs(box, append([]string{dir, r.cache}, t.needs...)), args...)
	}
	cmd := exec.CommandContext(runCtx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = environment()
	cmd.WaitDelay = 2 * time.Second
	isolateProcess(cmd)
	var stderr tail
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ending{}, err
	}
	if err := cmd.Start(); err != nil {
		return ending{}, fmt.Errorf("could not start %s: %w", lang.Name(), err)
	}
	dec := json.NewDecoder(io.LimitReader(stdout, maxReply))
	for {
		var rec record
		if dec.Decode(&rec) != nil {
			break // the end, or a line cut short when the process was stopped
		}
		each(&rec)
	}
	_, _ = io.Copy(io.Discard, stdout)
	err = cmd.Wait()

	switch {
	case ctx.Err() != nil:
		return ending{}, ctx.Err() // the caller gave up, not the program
	case runCtx.Err() != nil:
		return ending{timedOut: true}, nil
	case err != nil:
		return ending{crash: explainCrash(stderr.String(), err)}, nil
	}
	return ending{}, nil
}

func explainCrash(stderr string, err error) string {
	switch {
	case strings.Contains(stderr, "Stack overflow"):
		return "The program ran out of stack space. Is there a base case that stops the recursion?"
	case strings.Contains(stderr, "MemoryError"), strings.Contains(stderr, "OutOfMemory"):
		return "The program used too much memory and was stopped."
	}
	if s := strings.TrimSpace(stderr); s != "" {
		return "The program stopped unexpectedly: " + s
	}
	return "The program stopped unexpectedly (" + err.Error() + ")."
}

// tail keeps the first few kilobytes written to it.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	if room := 4096 - len(t.buf); room > 0 {
		t.buf = append(t.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.buf) }

func (r *Runner) tool(ctx context.Context, lang Language) (*tool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.tools[lang]; t != nil {
		return t, nil
	}
	var t *tool
	var err error
	switch lang {
	case Python:
		t, err = r.findPython(ctx)
	case CSharp:
		t, err = r.findDotnet(ctx)
	default:
		err = errors.New("unsupported language " + string(lang))
	}
	if err != nil {
		return nil, err // not remembered, so installing the tool and retrying works
	}
	r.tools[lang] = t
	return t, nil
}

// helper writes an embedded file into the cache and returns its path. The
// content is part of the name, so different versions of Leetal do not collide.
func (r *Runner) helper(name string, content []byte) (string, error) {
	sum := sha256.Sum256(content)
	dir := filepath.Join(r.cache, hex.EncodeToString(sum[:6]))
	path := filepath.Join(dir, name)
	if old, err := os.ReadFile(path); err == nil && string(old) == string(content) {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, content, 0o644)
}
