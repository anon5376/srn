package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Run the dispatcher in a child because usage, flag help and fail call os.Exit.
func TestCLIHelpAndResolve(t *testing.T) {
	if os.Getenv("SRN_TEST_DISPATCH") == "1" {
		os.Args = append([]string{"srn"}, os.Args[3:]...)
		main()
		return
	}
	run := func(code int, args ...string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIHelpAndResolve$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "SRN_TEST_DISPATCH=1")
		cmd.Dir = t.TempDir()
		b, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
			t.Fatalf("%v: %v: %s", args, err, b)
		}
		return string(b)
	}
	usage := run(2)
	for _, command := range strings.Fields("keygen genesis refund mcp fetch proxy gateway web search chain relay agent id transfer name status verify-proof verify-log") {
		if !strings.Contains(usage, "\n  srn "+command+" ") {
			t.Errorf("command missing from usage: %s", command)
		}
	}
	for _, role := range []string{"web", "chain", "relay", "agent"} {
		help := run(0, role, "-h")
		hasDefault := strings.Contains(help, "chain parameters file (default \"params.json\")")
		if role == "relay" {
			for _, flag := range []string{"-web-site-hourly-bytes", "-web-hourly-bytes", "-web-circuits"} {
				if !strings.Contains(help, flag+" ") {
					t.Errorf("relay help is missing %s", flag)
				}
			}
		}
		if (role == "web" || role == "agent") && !strings.Contains(help, "-allow-private-relays") {
			t.Errorf("%s help is missing the private relay override", role)
		}
		if !strings.Contains(help, "-params string") || hasDefault != (role != "web") {
			t.Errorf("incorrect -params default for %s", role)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "missing -name"},
		{[]string{"chat.site"}, "resolve needs -node"},
		{[]string{"chat.site", "-state-dir", "."}, "resolve needs -node"},
		{[]string{"-state-dir", ".", "chat.site"}, "resolve needs -node"},
		{[]string{"-name", "chat.site"}, "resolve needs -node"},
		{[]string{"first", "second"}, "resolve accepts one name"},
		{[]string{"chat.site", "-name", "other.site"}, "give the name once"},
	} {
		if got := run(1, append([]string{"name", "resolve"}, tc.args...)...); !strings.Contains(got, tc.want) {
			t.Errorf("resolve %v: %s, want %q", tc.args, got, tc.want)
		}
	}
}

func TestLocalNATDemoFlags(t *testing.T) {
	script, err := os.ReadFile("../../run_demo.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(script), "\n") {
		if strings.Contains(line, "B_FLAGS=(-nat") && strings.Contains(line, "-allow-private-relays") {
			return
		}
	}
	t.Fatal("local NAT demo must opt in to its loopback relay")
}
