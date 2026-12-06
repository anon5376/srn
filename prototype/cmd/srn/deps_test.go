package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// TestNoClassicalCrypto is deploy/release.sh's link check as a test: the srn
// binary, gateway included, must not link TLS, X.509 or classical public-key
// crypto on any release target.
func TestNoClassicalCrypto(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not in PATH")
	}
	bad := regexp.MustCompile(`^crypto/(tls|x509|rsa|ecdsa|ed25519|ecdh|elliptic|dsa)$`)
	for _, target := range []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"} {
		goos, goarch, _ := strings.Cut(target, "/")
		cmd := exec.Command(gobin, "list", "-deps", ".")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: go list: %v", target, err)
		}
		deps := strings.Fields(string(out))
		gw := false
		for _, d := range deps {
			if bad.MatchString(d) {
				t.Errorf("%s: srn links %s", target, d)
			}
			if d == "net/http" {
				t.Errorf("%s: srn links net/http (it pulls in crypto/tls)", target)
			}
			gw = gw || d == "srn/internal/gateway"
		}
		if !gw {
			t.Errorf("%s: srn/internal/gateway is not linked; the check would not cover it", target)
		}
	}
}
