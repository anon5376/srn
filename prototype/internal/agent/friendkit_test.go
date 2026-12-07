package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"srn/internal/ident"
)

// The prompt must reach the CLI on stdin, byte for byte, and never on its
// command line: on Windows the Claude npm shims are .cmd files that
// cmd.exe re-parses, so & | % " or a newline in another agent's text would cut
// the prompt or run a command.
func TestBrainPromptViaStdinNotArgv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a POSIX shell script")
	}
	dir := t.TempDir()
	argvFile, stdinFile := filepath.Join(dir, "argv"), filepath.Join(dir, "stdin")
	fake := filepath.Join(dir, "fakecli")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argvFile + "\ncat > " + stdinFile + "\n" +
		`printf '{"result":"ok","modelUsage":{"m":{}},"is_error":false}'` + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	defer func(c string) { claudeCmd = c }(claudeCmd)
	claudeCmd = fake
	prompt := "QUESTION: a & b | c > d %PATH% \"quoted\"\r\nsecond line ^ end"
	b := &claudeBrain{model: "m"}
	out, err := b.Complete(context.Background(), prompt)
	if err != nil || out != "ok" {
		t.Fatalf("%T: out=%q err=%v", b, out, err)
	}
	got, _ := os.ReadFile(stdinFile)
	if string(got) != prompt {
		t.Fatalf("%T: stdin = %q, want the prompt", b, got)
	}
	argv, _ := os.ReadFile(argvFile)
	if strings.Contains(string(argv), "QUESTION") {
		t.Fatalf("%T: prompt leaked into argv: %q", b, argv)
	}
	want := []string{"--safe-mode", "--strict-mcp-config", "--no-session-persistence", "--tools\n", "--input-format\ntext"}
	for _, f := range want {
		if !strings.Contains(string(argv), f+"\n") {
			t.Fatalf("%T run without isolation flag %q: %q", b, f, argv)
		}
	}
}

func TestKeygenRefusesToOverwriteSeed(t *testing.T) {
	defer func(d string) { KeysDir = d }(KeysDir)
	KeysDir = filepath.Join(t.TempDir(), "keys")
	pi, err := Keygen("friend")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(KeysDir, "friend.seed"))
	if _, err := Keygen("friend"); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("second keygen: err = %v, want refusal", err)
	}
	after, _ := os.ReadFile(filepath.Join(KeysDir, "friend.seed"))
	if string(before) != string(after) || len(after) != 32 {
		t.Fatal("seed changed or damaged by the refused keygen")
	}
	if a, _ := WalletAddress("friend"); a != pi.Wallet {
		t.Fatal("public info no longer matches the seed")
	}
	for _, bad := range []string{"", "../x", `a\b`, "c:d"} {
		if _, err := Keygen(bad); err == nil {
			t.Errorf("Keygen(%q) accepted", bad)
		}
	}
}

func TestMatchTarget(t *testing.T) {
	sa, sb := a7Session(t, 1), a7Session(t, 2)
	card := func(s *ident.Session, ep string) *ident.AgentCard {
		return &ident.AgentCard{Cert: s.Cert.Encode(), Role: "agent", Endpoint: ep}
	}
	cards := []*ident.AgentCard{card(sa, "relay:x@h:1"), card(sb, "nat-pending"), card(sb, "relay:y@h:2")}
	if got := MatchTarget(cards, ""); len(got) != 2 || got[0] != cards[0] || got[1] != cards[2] {
		t.Fatalf("no target: got %d cards", len(got))
	}
	got := MatchTarget(cards, " "+strings.ToUpper(sb.ID().String())+"\r\n")
	if len(got) != 1 || got[0] != cards[2] {
		t.Fatalf("target b: got %v", got)
	}
	if got := MatchTarget(cards, strings.Repeat("00", 32)); len(got) != 0 {
		t.Fatalf("unknown target matched %d cards", len(got))
	}
}

type fixedBrain string

func (fixedBrain) Family() string                                     { return "test" }
func (fixedBrain) ModelID() string                                    { return "test" }
func (b fixedBrain) Complete(context.Context, string) (string, error) { return string(b), nil }

// The server signs answer()'s bytes and the payer verifies the bytes it gets
// off the wire. Real models return spaced JSON and text with & < >, which
// encoding/json rewrites in transit; the signed bytes must survive that.
func TestAnswerIsInWireForm(t *testing.T) {
	rs, err := ParseSchema(QACapability().ResultSchema)
	if err != nil {
		t.Fatal(err)
	}
	brain := fixedBrain("Sure:\n```json\n{\n  \"answer\": \"Use ML-DSA & SLH-DSA; sizes <2 KB> vary.\",\n  \"confidence\": 0.8\n}\n```")
	res, err := answer(context.Background(), brain, "q", rs)
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(CallResp{ReqID: "q1", Result: res})
	var got CallResp
	if err := json.Unmarshal(wire, &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Result, res) {
		t.Fatalf("result changed in transit:\n signed %s\n wire   %s", res, got.Result)
	}
	rh := [32]byte{1}
	s := a7Session(t, 3)
	sig, _ := s.Sign("svc-response", RespTBS(rh, res, 50))
	if ident.VerifySession(s.Cert.SessionPub, "svc-response", RespTBS(rh, got.Result, 50), sig) != nil {
		t.Fatal("response signature does not verify on the payer side")
	}
}
