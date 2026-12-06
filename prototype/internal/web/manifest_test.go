package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"srn/internal/ident"
)

func writeSitePage(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestBuildManifest(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"index.html":      "<title>Home</title><meta name=description content=site>",
		"docs/index.html": "<h1>Docs</h1>", "docs/index.md": "# twin",
		"a.html": "<title>A</title>", "a.md": "# Alternate",
		"notes.md": "# Notes", "old.htm": "<h1>Old", "white space.md": "# Space",
		".hidden/x.html": "secret", "docs/.x.md": "secret", "big.html": "<title>Too big</title>" + strings.Repeat("x", maxTitleFile),
	} {
		writeSitePage(t, dir, name, body)
	}
	outside := t.TempDir()
	writeSitePage(t, outside, "escape.html", "<title>Secret</title>")
	if err := os.Symlink(filepath.Join(outside, "escape.html"), filepath.Join(dir, "escape.html")); err != nil {
		t.Fatal(err)
	}
	var host ident.ID
	host[0] = 120
	m, err := BuildManifest(dir, host)
	if err != nil {
		t.Fatal(err)
	}
	want := []ManifestPage{{"/", "Home", "/?format=md"}, {"/a.html", "A", "/a.md"}, {"/big.html", "", "/big.html?format=md"}, {"/docs/", "Docs", "/docs/index.md"}, {"/notes.md", "Notes", "/notes.md"}, {"/old.htm", "Old", "/old.htm?format=md"}, {"/white%20space.md", "Space", "/white%20space.md"}}
	if m.Version != 1 || m.Host != HostID(host) || m.Name != "Home" || m.Description != "site" || !slices.Equal(m.Pages, want) {
		t.Fatalf("%+v", m)
	}
}
func TestManifestOverrides(t *testing.T) {
	dir := t.TempDir()
	host := ident.ID{9}
	writeSitePage(t, dir, "index.html", "<h1>Default</h1>")
	writeSitePage(t, dir, SiteManifestFile, `{"srn_agent":12,"host":"wrong","name":"Own","description":"Description","max_pages":4,"index":false,"services":[{"name":"wallet.svc","description":"Wallet","schemas":["f"],"caps":["a"]}],"pages":[{"path":"other"},{"path":"//outside/x"},{"path":"/x","title":"X","markdown":"/x.md"}]}`)
	m, err := BuildManifest(dir, host)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	expected := `{"srn_agent":1,"host":"` + HostID(host) + `","name":"Own","description":"Description","max_pages":4,"index":false,"services":[{"name":"wallet.svc","description":"Wallet","schemas":["f"],"caps":["a"]}],"pages":[{"path":"/x","title":"X","markdown":"/x.md"}]}`
	if json.Unmarshal(data, &got) != nil || json.Unmarshal([]byte(expected), &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong JSON: %s", data)
	}
	writeSitePage(t, dir, SiteManifestFile, `{"pages":[]}`)
	m, err = BuildManifest(dir, host)
	if err != nil || m.Pages == nil || len(m.Pages) != 0 || m.Name != "Default" {
		t.Fatalf("empty override: %+v %v", m, err)
	}
}
func TestManifestMalformed(t *testing.T) {
	dir := t.TempDir()
	host := ident.ID{1}
	writeSitePage(t, dir, SiteManifestFile, `{"name":"ignored", "index":"wrong type"}`)
	m, err := BuildManifest(dir, host)
	if err != nil || m.Name != HostID(host) || m.Index != nil || m.Pages == nil {
		t.Fatalf("%+v %v", m, err)
	}
}
