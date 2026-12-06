package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Invoke genesis in a subprocess because rejected flag combinations call fail.
func TestGenesisTierHeight(t *testing.T) {
	if args := os.Getenv("SRN_TEST_GENESIS_ARGS"); args != "" {
		var flags []string
		if err := json.Unmarshal([]byte(args), &flags); err != nil {
			t.Fatal(err)
		}
		genesis(flags)
		return
	}
	for _, tc := range []struct {
		name  string
		flags []string
		want  int64
		valid bool
	}{
		{"default", nil, 0, true},
		{"legacy", []string{"-names-v2-height", "-1"}, -1, true},
		{"delayed", []string{"-names-v2-height", "100"}, 100, true},
		{"explicit_omit", []string{"-names-tiers-height", "-1"}, -1, true},
		{"explicit_later", []string{"-names-v2-height", "100", "-names-tiers-height", "110"}, 110, true},
		{"tiers_without_v2", []string{"-names-v2-height", "-1", "-names-tiers-height", "0"}, 0, false},
		{"tiers_before_v2", []string{"-names-v2-height", "100", "-names-tiers-height", "0"}, 0, false},
		{"invalid_negative", []string{"-names-tiers-height", "-2"}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "params.json")
			flags, err := json.Marshal(append([]string{"-out", out}, tc.flags...))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestGenesisTierHeight$")
			cmd.Env = append(os.Environ(), "SRN_TEST_GENESIS_ARGS="+string(flags))
			log, err := cmd.CombinedOutput()
			if (err == nil) != tc.valid {
				t.Fatalf("genesis: %v %s", err, log)
			}
			if !tc.valid {
				return
			}
			var params map[string]json.RawMessage
			b, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &params); err != nil {
				t.Fatal(err)
			}
			raw, ok := params["names_tiers_height"]
			var height int64
			if ok && json.Unmarshal(raw, &height) != nil {
				t.Fatalf("invalid height %s", raw)
			}
			if ok != (tc.want >= 0) || ok && height != tc.want {
				t.Fatalf("tiers height %s, want %d (-1 absent)", raw, tc.want)
			}
		})
	}
}
