package web

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const articleURL = "srn://site/docs/page.html"

func TestConvertHTML(t *testing.T) {
	for _, tc := range []struct{ name, html, md string }{
		{"headings", "<h1>One</h1><h2>Two</h2><h6>Six</h6>", "# One\n\n## Two\n\n###### Six\n"},
		{"inline", "<p>With <em>one</em>, <strong>two</strong> and <code>3</code>.</p><p>Done.</p>", "With *one*, **two** and `3`.\n\nDone.\n"},
		{"list", "<ul><li>A<ol><li>B<li>C</ol><li>D</ul>", "- A\n  1. B\n  1. C\n- D\n"},
		{"list paragraphs", "<ul><li><p>One</p></li><li><p>Two</p></li></ul>", "- One\n- Two\n"},
		{"linked heading", "<h1><a href=/page>Page</a></h1>", "# [Page](srn://site/page)\n"},
		{"links", `<a href=n>n</a> <a href="srn://elsewhere/a">a</a> <a href=../b>b</a> <a href=#part>part</a>`, "[n](srn://site/docs/n) [a](srn://elsewhere/a) [b](srn://site/b) [part](srn://site/docs/page.html#part)\n"},
		{"base", `<head><base href="/v/"></head><a href=p>P</a>`, "[P](srn://site/v/p)\n"},
		{"unsafe base", `<base href="https://site/"> <a href=p>P</a>`, "[P](srn://site/docs/p)\n"},
		{"schemes", `<a href="javascript:f()">JS</a> <a href="https://example.org/a">web</a> <a href=mailto:redacted>mail</a>`, "JS [web](https://example.org/a) [mail](mailto:redacted)\n"},
		{"images", `<img src=/cat.png alt="My cat"><img src=/none.png>`, "![My cat](srn://site/cat.png)\n"},
		{"fence", "<pre><code>a\n  b &lt; c\n</code></pre>", "```\na\n  b < c\n```\n"},
		{"blockquote", "<blockquote><p>one</p><p>two</p></blockquote>", "> one\n> \n> two\n"},
		{"tables", "<table><tr><th>A</th><th>B</th></tr><tr><td>x</td><td>y</td></tr></table>", "| A | B |\n| --- | --- |\n| x | y |\n"},
		{"complex table", "<table><tr><td colspan=2>A</td></tr><tr><td>x</td><td>y</td></tr></table>", "A\n\nx | y\n"},
		{"excluded", `<script>let x="<a>";</script><style>x</style><nav>x</nav><footer>x</footer><p hidden>x</p><p aria-hidden=TRUE>x</p><form>x</form><svg>x</svg>OK`, "OK\n"},
		{"entities", "one&nbsp; two &amp; &#x1F600; &#169; &rarr; &mdash;", "one two & 😀 © → —\n"},
		{"broken", "<!doctype html><!-- skip --><P class=x>a<P>b 2 < 3 <B>yes", "a\n\nb 2 \\< 3 **yes**\n"},
		{"CDATA", "<![CDATA[a &amp; b]]>", "a &amp; b\n"},
		{"escaped", "<p>*not bold*</p><p># not heading</p><p>[x](y)</p><p>1. x</p><p>- x</p><p>+ x</p>", "\\*not bold\\*\n\n\\# not heading\n\n\\[x\\](y)\n\n1\\. x\n\n\\- x\n\n\\+ x\n"},
		{"title fallback", "<h1>Hello   there</h1><p>Body", "# Hello there\n\nBody\n"},
		{"title with inline", "<title>A &amp; B</title><h1>A &amp; <em>B</em></h1>", "# A & *B*\n"},
		{"definition list", "<dl><dt>Term</dt><dd>Meaning</dd></dl>", "Term\n\nMeaning\n"},
		{"br hr", "<p>one<br>two</p><hr>", "one\ntwo\n\n---\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := ConvertHTML([]byte(tc.html), articleURL)
			if page.Markdown != tc.md {
				t.Errorf("got %q, want %q", page.Markdown, tc.md)
			}
			if again := ConvertHTML([]byte(tc.html), articleURL); !reflect.DeepEqual(page, again) {
				t.Fatal("nondeterministic conversion")
			}
		})
	}
}
func TestPageMetadataAndText(t *testing.T) {
	p := ConvertHTML([]byte(`<head><title> Page   title </title><meta name=description content="about this"><meta name=ROBOTS content="follow, NOINDEX"></head>
      <h1>Intro</h1><ul><li>Go <a href="p#one">there</a></li></ul><p><a href="p#two">again</a> <a href="https://a.test/">ext</a></p>`), articleURL)
	if p.Title != "Page title" || p.Description != "about this" || !p.NoIndex || !slices.Equal(p.Links, []string{"srn://site/docs/p"}) {
		t.Fatalf("%+v", p)
	}
	if want := "Page title\n\nIntro\n\n- Go there <srn://site/docs/p#one>\n\nagain <srn://site/docs/p#two> ext <https://a.test/>\n"; p.Text != want {
		t.Fatalf("text %q, want %q", p.Text, want)
	}
	if !ConvertHTML([]byte("<meta name=robots content=none>"), articleURL).NoIndex {
		t.Fatal("robots none ignored")
	}
	if p := ConvertHTML([]byte("<h1>Hello there</h1>"), articleURL); p.Title != "Hello there" {
		t.Fatal(p.Title)
	}
}
func TestParseMarkdown(t *testing.T) {
	md := "```md\n# False title\n[ignore](/no)\n```\n# *First*\n## Sub\n[A](../a#one) <srn://site/a#two> ![img](/image) [B](srn://other/b)\n`[code](/no)`\n"
	p := ParseMarkdown(md, articleURL)
	if p.Title != "First" || p.Markdown != md || !slices.Equal(p.Links, []string{"srn://site/a", "srn://other/b"}) {
		t.Fatalf("%+v", p)
	}
	want := "# False title\n[ignore](/no)\nFirst\nSub\nA <../a#one> srn://site/a#two img B <srn://other/b>\n[code](/no)\n"
	if p.Text != want || p.Text != MarkdownToText(md) {
		t.Fatal(p.Text)
	}
}
func TestMarkdownToText(t *testing.T) {
	if got := MarkdownToText("**bold *and italic***"); got != "bold and italic" {
		t.Fatalf("nested emphasis: %q", got)
	}
	md := "# Hello\n\n**strong**, _em_, snake_case and `**literal**`.\n1. [next](srn://site/n)\n\\*literal\\*"
	want := "Hello\n\nstrong, em, snake_case and **literal**.\n- next <srn://site/n>\n*literal*"
	if s := MarkdownToText(md); s != want {
		t.Fatalf("got %q", s)
	}
}
func TestResolveSRN(t *testing.T) {
	for ref, want := range map[string]string{"../a?q=1#f": "srn://site/a?q=1", "#x": articleURL, "//other/x": "srn://other/x", "https://a/": "", "javascript:test": "", "srn://bad@foo/": "", "%zz": ""} {
		if got := ResolveSRN(articleURL, ref); got != want {
			t.Errorf("%q -> %q, want %q", ref, got, want)
		}
	}
}
func TestConvertHTMLBounds(t *testing.T) {
	input := bytes.Repeat([]byte("<div>"), 4<<20)
	p := ConvertHTML(input, articleURL)
	if p.Markdown != "\n" || len(p.Links) != 0 {
		t.Fatal("unexpected nested markup output")
	}
	input = append(bytes.Repeat([]byte("a"), maxPageBytes), []byte("UNREAD")...)
	if p = ConvertHTML(input, articleURL); len(p.Markdown) > maxPageBytes+1 || strings.Contains(p.Markdown, "UNREAD") {
		t.Fatal("input or output exceeded limit")
	}
}
func FuzzConvertHTML(f *testing.F) {
	for _, s := range []string{"", "2 < 3", "<!--", "<title>Hello", "<p>a<p>b", "<a href='/x#f'>x", "<script>'<a>'</script>", "<![CDATA[a]]>", "<table><tr><td><table>", "<p x='>", "\xff"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		p := ConvertHTML(b, articleURL)
		for _, link := range p.Links {
			if !strings.HasPrefix(link, "srn://") {
				t.Fatalf("invalid link %q", link)
			}
		}
	})
}
