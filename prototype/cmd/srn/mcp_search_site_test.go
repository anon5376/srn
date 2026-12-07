package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"srn/internal/web"
)

// Without a local index, srn_search asks the network search site: "search"
// on the live single-label chain first, then "search.site".
func TestSearchFallsBackToNetworkSearchSite(t *testing.T) {
	const body = `{"results":[{"title":"SRN notes","url":"srn://notes/","snippet":"post-quantum"}]}`
	for _, tc := range []struct {
		name, serving, verified string
		ok                      bool
	}{
		{"live single-label name", "search", "search", true},
		{"two-label name", "search.site", "search.site", true},
		{"wrong verified name", "search", "evil", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked []string
			b := &srnBackend{index: t.TempDir(), fetchURL: func(_ context.Context, u *web.URL) (*web.Response, error) {
				asked = append(asked, u.Name)
				if u.Name != tc.serving {
					return nil, errors.New("name not found")
				}
				return &web.Response{Code: 200, VerifiedName: tc.verified, Body: []byte(body)}, nil
			}}
			out, err := b.search(context.Background(), "post", 5)
			if tc.ok != (err == nil) || tc.ok && !strings.Contains(out, "srn://notes/") {
				t.Fatalf("out=%q err=%v asked=%v", out, err, asked)
			}
			if asked[0] != "search" {
				t.Fatalf("first lookup %q, want the live name \"search\"", asked[0])
			}
		})
	}
}
