package dht

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

// EndpointFilter is asked before every contact is dialed; a refusal skips
// the contact without any connection attempt.
func TestEndpointFilter(t *testing.T) {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{1}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n := New(s, &ident.AgentCard{}, nil)
	refused := errors.New("private")
	var asked string
	n.EndpointFilter = func(ep string) (string, error) { asked = ep; return "", refused }
	if err := n.call(&ident.AgentCard{Cert: s.Cert.Encode(), Endpoint: "127.0.0.1:1"}, "dht.ping", nil, nil); !errors.Is(err, refused) || asked != "127.0.0.1:1" {
		t.Fatalf("err %v, asked %q", err, asked)
	}
}
