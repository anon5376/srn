package agent_test

import (
	"bytes"
	"strings"
	"testing"

	"srn/internal/agent"
	"srn/internal/verify"
)

func TestOversizedServedEventVerifies(t *testing.T) {
	dir := t.TempDir()
	agent.WriteAuditFixture(t, dir)
	var report bytes.Buffer
	if !verify.Run(dir, &report) || !strings.Contains(report.String(), "payload truncations 1") {
		t.Fatal(report.String())
	}
}
