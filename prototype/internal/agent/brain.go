// Package agent implements SRN agents: an LLM "brain" behind a protocol
// shell. The brain proposes text; code disposes: payment amounts, channel
// limits, capability policy and schema validation never depend on model output.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Brain is a language model backend.
type Brain interface {
	Family() string  // model family (attested)
	ModelID() string // concrete model identifier (attested)
	Complete(ctx context.Context, prompt string) (string, error)
}

// NewBrain returns a backend by kind: "claude" or "stub:<family>".
func NewBrain(kind, model string) (Brain, error) {
	switch {
	case kind == "claude":
		if model == "" {
			model = "claude-haiku-5-5"
		}
		if _, err := exec.LookPath(claudeCmd); err != nil {
			return nil, errors.New("brain: claude CLI not found")
		}
		if err := requireFlags(claudeCmd, []string{"--help"}, claudeRequired); err != nil {
			return nil, fmt.Errorf("brain: refusing to run claude without isolation: %v (update Claude Code, or use -brain stub)", err)
		}
		return &claudeBrain{model: model}, nil
	case kind == "codex":
		return nil, errors.New("codex answering is disabled in this release: Codex's read-only sandbox can read this account's files, including wallet keys. Use -brain claude (no tools, no file access).")
	case strings.HasPrefix(kind, "stub"):
		fam := strings.TrimPrefix(strings.TrimPrefix(kind, "stub"), ":")
		if fam == "" {
			fam = "stub"
		}
		return &stubBrain{fam}, nil
	}
	return nil, fmt.Errorf("brain: unknown kind %q", kind)
}

// CLI program names (variables so tests can point them at a fake CLI).
var claudeCmd = "claude"

// feedStdin passes the prompt on stdin, never on the command line. Prompts carry
// text from other agents, and on Windows the npm installs can use
// claude.cmd shims that run through cmd.exe, which re-parses its
// command line: an argument containing & | > % or a newline would be cut off or
// run as a command, and cmd.exe also caps the line at 8191 characters. WaitDelay
// bounds Wait after a timeout kill, because killing the shim does not kill the
// node process under it, which keeps the output pipes open.
func feedStdin(cmd *exec.Cmd, prompt string) {
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
}

type claudeBrain struct{ model string }

// Isolation is fail-closed: a CLI whose --help does not list every flag below
// is refused, never run with fewer protections. Peer agents' text reaches the
// operator's logged-in CLI, so it must not see their own setup:
//   - --safe-mode skips CLAUDE.md, skills, plugins, hooks and MCP servers
//     while keeping the normal login;
//   - --strict-mcp-config loads no MCP server not named on the command line;
//   - --no-session-persistence writes no session the operator could resume;
//   - --tools "" gives the model no built-in tools (no file or shell access);
//   - --print with --input-format text reads the prompt from stdin (feedStdin),
//     never from the command line.
var claudeRequired = []string{"--print", "--safe-mode", "--strict-mcp-config", "--no-session-persistence", "--tools", "--input-format", "--output-format", "--model"}

// requireFlags runs `cmd args...` (a --help) and fails unless its output lists
// every flag in want as a whole word.
func requireFlags(name string, args, want []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	help, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	var missing []string
	for _, f := range want {
		if !regexp.MustCompile(`(^|[\s,\[])` + regexp.QuoteMeta(f) + `([\s,=\]]|$)`).Match(help) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("this CLI does not support %s", strings.Join(missing, " "))
	}
	return nil
}

func (b *claudeBrain) Family() string  { return "anthropic-claude" }
func (b *claudeBrain) ModelID() string { return b.model }
func (b *claudeBrain) Complete(ctx context.Context, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeCmd, "--print", "--model", b.model, "--output-format", "json", "--input-format", "text",
		"--safe-mode", "--strict-mcp-config", "--no-session-persistence", "--tools", "")
	cmd.Dir = os.TempDir()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	feedStdin(cmd, prompt)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("claude: %v: %s", err, tail(errb.String()))
	}
	var r struct {
		Result     string                     `json:"result"`
		ModelUsage map[string]json.RawMessage `json:"modelUsage"`
		IsError    bool                       `json:"is_error"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return "", fmt.Errorf("claude: bad json: %v", err)
	}
	if r.IsError {
		return "", fmt.Errorf("claude: error result: %s", tail(r.Result))
	}
	if _, ok := r.ModelUsage[b.model]; !ok && len(r.ModelUsage) > 0 {
		return "", fmt.Errorf("claude: served by unexpected model %v (attested %s)", keys(r.ModelUsage), b.model)
	}
	return r.Result, nil
}

// stubBrain is deterministic and offline. A run that uses it does NOT meet the
// "different model families" criterion; run_demo labels it so.
type stubBrain struct{ fam string }

func (b *stubBrain) Family() string  { return "stub-" + b.fam }
func (b *stubBrain) ModelID() string { return "stub-deterministic-v1" }
func (b *stubBrain) Complete(_ context.Context, prompt string) (string, error) {
	switch {
	case strings.Contains(prompt, "QUESTIONS_JSON"):
		return `{"questions":["What is a hash chain payment?","Why burn fees?","What does ML-KEM provide?"]}`, nil
	case strings.Contains(prompt, "ANSWER_JSON"):
		return `{"answer":"(stub) A deterministic placeholder answer.","confidence":0.5}`, nil
	case strings.Contains(prompt, "VERDICT_JSON"):
		return `{"useful":true,"note":"stub verdict"}`, nil
	}
	return "stub", nil
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

func keys(m map[string]json.RawMessage) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ExtractJSON returns the first top-level JSON object in s (models often wrap JSON in prose or fences).
func ExtractJSON(s string) (json.RawMessage, error) {
	start := strings.Index(s, "{")
	for start >= 0 {
		dec := json.NewDecoder(strings.NewReader(s[start:]))
		var v json.RawMessage
		if err := dec.Decode(&v); err == nil {
			return v, nil
		}
		next := strings.Index(s[start+1:], "{")
		if next < 0 {
			break
		}
		start += 1 + next
	}
	return nil, errors.New("no JSON object in model output")
}
