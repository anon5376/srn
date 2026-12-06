package search

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTokenize(t *testing.T) {
	word := strings.Repeat("界", 64)
	got := Tokenize("CAFÉ_ёж.東京 ٣7—x! " + word + " " + word + "界 end")
	want := []string{"café", "ёж", "東京", "٣7", "x", word, "end"}
	if !slices.Equal(got, want) {
		t.Fatalf("tokens: %q", got)
	}
}

func TestBM25(t *testing.T) {
	ix := NewIndex()
	for _, d := range []Doc{
		{URL: "a", Title: "fern", Text: "lake"},
		{URL: "b", Text: "fern fern"},
		{URL: "c", Text: "fern lake"},
		{URL: "d", Text: "fern lake hill rock"},
		{URL: "e", Text: "fern lake"},
	} {
		ix.Add(d)
	}
	hits := ix.Search("FERN fern", 100)
	// N=5, df=5, average length=12/5. Title TF=3, repeated body
	// TF=2. Equal body TF and length in c/e give a URL tie-break.
	want := []string{"a", "b", "c", "e", "d"}
	if len(hits) != len(want) {
		t.Fatalf("got %d hits", len(hits))
	}
	for i, u := range want {
		if hits[i].Doc.URL != u {
			t.Fatalf("hit %d: %s, want %s", i, hits[i].Doc.URL, u)
		}
	}
	titleScore := math.Log(1+0.5/5.5) * 3 * 2.2 / (3 + 1.2*(0.25+0.75*2/2.4))
	if math.Abs(hits[0].Score-titleScore) > 1e-12 {
		t.Fatalf("score %g want %g", hits[0].Score, titleScore)
	}
	if !slices.Equal(hits[0].Terms, []string{"fern"}) {
		t.Fatal(hits[0].Terms)
	}
	if ix.Search("hill", 1)[0].Score <= hits[4].Score {
		t.Fatal("rare term should carry more weight at equal TF and length")
	}
	if got := ix.Search("fern lake", 5); got[4].Doc.URL != "b" {
		t.Fatal("all four documents with both terms should precede b")
	}
	if len(ix.Search("fern", 2)) != 2 {
		t.Fatal("limit ignored")
	}
	for _, q := range []string{"", "???", "ocean"} {
		if len(ix.Search(q, 5)) != 0 {
			t.Fatalf("unexpected match for %q", q)
		}
	}
	if len(ix.Search("fern", 0)) != 0 {
		t.Fatal("zero limit")
	}
}

func TestIndexReplacementAndRemoveSite(t *testing.T) {
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://aaa/", Site: "aaa", Text: "old"})
	ix.Add(Doc{URL: "srn://bbb/", Site: "bbb", Text: "keep"})
	ix.Add(Doc{URL: "srn://aaa/", Site: "aaa", Title: "new"})
	if ix.Len() != 2 || len(ix.Search("old", 5)) != 0 || len(ix.Search("new", 5)) != 1 {
		t.Fatal("replacement left stale postings")
	}
	ix.RemoveSite("aaa")
	if ix.Len() != 1 || len(ix.Search("new", 5)) != 0 || ix.Docs()[0].Site != "bbb" {
		t.Fatal("bad site removal")
	}
}

func TestSnippet(t *testing.T) {
	terms := map[string]bool{"blue": true, "星": true}
	prefix := strings.Repeat("水 ", 200)
	got := snippet(prefix+"Blue 星 "+prefix, terms)
	if !strings.Contains(got, "Blue 星") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) > 240 {
		t.Fatal(got)
	}
	got = snippet("Start "+prefix, terms)
	if !strings.HasPrefix(got, "Start ") || !strings.HasSuffix(got, "…") || utf8.RuneCountInString(got) > 240 {
		t.Fatal(got)
	}
	if got := snippet("short", terms); got != "short" {
		t.Fatal(got)
	}
	// An isolated early match must not hide a later passage with both terms.
	text := "blue " + prefix + "blue " + strings.Repeat("水 ", 100) + "星 " + prefix
	if got := snippet(text, terms); !strings.Contains(got, "blue") || !strings.Contains(got, "星") || utf8.RuneCountInString(got) > 240 {
		t.Fatalf("multi-term snippet: %q", got)
	}
}

func BenchmarkIndexAndSearch10000(b *testing.B) {
	docs := make([]Doc, 10000)
	for i := range docs {
		docs[i] = Doc{URL: fmt.Sprintf("srn://pages/%d", i), Title: fmt.Sprintf("Note %d", i), Text: fmt.Sprintf("Collected field notes from district %d", i%100)}
	}
	for b.Loop() {
		ix := NewIndex()
		for _, d := range docs {
			ix.Add(d)
		}
		if len(ix.Search("field 42", 20)) != 20 {
			b.Fatal("missing hits")
		}
	}
}
