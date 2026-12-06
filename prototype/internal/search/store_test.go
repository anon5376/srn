package search

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"srn/internal/web"
)

func TestSaveLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index")
	ix, err := Load(dir)
	if err != nil || ix.Len() != 0 {
		t.Fatalf("load missing: %v", err)
	}
	ix.Add(Doc{URL: "srn://bbb/", Site: "bbb", Text: "hello world"})
	if err := ix.Save(dir); err != nil {
		t.Fatal(err)
	}
	sess := crawlSession(t, 77)
	body := []byte("# hello\n\na note\n")
	sig, err := web.SignContent(sess, "/", 200, "text/markdown", body, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pg, _ := pageOf("text/markdown", body, "srn://aaa/") // a signed doc shows what was signed
	ix.Add(Doc{URL: "srn://aaa/", Site: "aaa", Title: pg.Title, Text: pg.Text, ContentType: "text/markdown", ContentSig: sig, Signed: true, Converted: "server-md",
		ServerID: sess.ID().String(), Fetched: time.Unix(123, 0).UTC(), Proof: &Proof{Target: "/", Status: 200, Body: body, Cert: sess.Cert.Encode()}})
	if err := ix.Save(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "docs.json" {
		t.Fatalf("unexpected files %v: %v", entries, err)
	}
	st, err := entries[0].Info()
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("private snapshot: %v %v", st, err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ix.Docs(), got.Docs()) || !reflect.DeepEqual(ix.Search("hello", 5), got.Search("hello", 5)) {
		t.Fatal("round trip changed docs or hits")
	}
	// "signed" is re-earned on load: a doc whose stored proof no longer
	// verifies (edited body, or no proof) loads as unsigned.
	d := got.Docs()[0]
	d.Proof.Body = []byte("# hello\n\nan edited note\n")
	got.Add(d)
	got.Add(Doc{URL: "srn://ccc/", Site: "ccc", Text: "claims", ContentSig: sig, Signed: true, ServerID: sess.ID().String()})
	if err := got.Save(dir); err != nil {
		t.Fatal(err)
	}
	again, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range again.Docs() {
		if d.Signed {
			t.Fatalf("%s kept signed without a valid proof", d.URL)
		}
	}
}

func TestLoadCorrupt(t *testing.T) {
	dir := t.TempDir()
	for _, data := range []string{"[", "[] trailing", "null", "[{}]"} {
		if err := os.WriteFile(filepath.Join(dir, "docs.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if ix, err := Load(dir); err == nil || ix != nil {
			t.Fatalf("accepted %q", data)
		}
	}
}
