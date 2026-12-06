package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeHelpCLI writes a POSIX script that prints help listing the given flags.
func fakeHelpCLI(t *testing.T, flags []string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI is a POSIX shell script")
	}
	var help strings.Builder
	for _, f := range flags {
		help.WriteString("  " + f + " <x>   some description\n")
	}
	p := filepath.Join(t.TempDir(), "fakecli")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat <<'HELP'\nUsage: fake [options]\n"+help.String()+"HELP\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func without(list []string, drop string) []string {
	var out []string
	for _, f := range list {
		if f != drop {
			out = append(out, f)
		}
	}
	return out
}

// A claude CLI that cannot isolate the operator's setup is refused, flag by
// flag: the brain never runs with fewer protections than it asks for.
func TestClaudeBrainFailsClosedWithoutIsolation(t *testing.T) {
	defer func(c string) { claudeCmd = c }(claudeCmd)
	claudeCmd = fakeHelpCLI(t, claudeRequired)
	if _, err := NewBrain("claude", "m"); err != nil {
		t.Fatalf("CLI with every isolation flag refused: %v", err)
	}
	for _, f := range claudeRequired {
		claudeCmd = fakeHelpCLI(t, without(claudeRequired, f))
		_, err := NewBrain("claude", "m")
		if err == nil || !strings.Contains(err.Error(), "refusing") || !strings.Contains(err.Error(), f) {
			t.Fatalf("CLI without %s: err = %v, want refusal naming it", f, err)
		}
	}
	// A flag mentioned only inside another word does not count.
	claudeCmd = fakeHelpCLI(t, append(without(claudeRequired, "--safe-mode"), "--safe-mode-lite"))
	if _, err := NewBrain("claude", "m"); err == nil {
		t.Fatal("--safe-mode-lite accepted as --safe-mode")
	}
}

// The whole agent refuses to start (before any network) with such a CLI.
func TestAgentRefusesToStartWithUnisolatedClaude(t *testing.T) {
	defer func(c, d string) { claudeCmd, KeysDir = c, d }(claudeCmd, KeysDir)
	dir := t.TempDir()
	KeysDir = filepath.Join(dir, "keys")
	if _, err := Keygen("a"); err != nil {
		t.Fatal(err)
	}
	params := filepath.Join(dir, "params.json")
	os.WriteFile(params, []byte("{}"), 0o644)
	claudeCmd = fakeHelpCLI(t, []string{"--print", "--model", "--output-format", "--tools"}) // an old CLI
	n, err := Start(Config{Role: "agent", Name: "a", NAT: true, Brain: "claude", ParamsPath: params, LogPath: filepath.Join(dir, "a.log")})
	if err == nil || n != nil || !strings.Contains(err.Error(), "--safe-mode") {
		t.Fatalf("Start with an unisolated claude CLI: node=%v err=%v, want refusal", n, err)
	}
}
