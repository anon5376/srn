package search

// The search site (srn search -serve): one in-process web.App answering
//
//	GET /?q=words[&start=N]   results page (plain early-web HTML)
//	GET /?q=words&format=md   the same results as Markdown (also Accept: text/markdown); format=txt for plain text
//	GET /search.json?q=words  the same results as JSON for programs
//
// Every response is signed by the web.Server that hosts the App, like any
// srn web site.

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"srn/internal/ident"
	"srn/internal/web"
)

const (
	pageSize  = 10
	maxHits   = 1000 // results ranked per query
	maxQuery  = 200  // bytes of query text kept
	maxStart  = maxHits - pageSize
	siteTitle = "SRN search"
)

// Site serves an Index. The index can be swapped while serving (after a recrawl).
type Site struct {
	idx     atomic.Pointer[Index]
	crawled atomic.Int64 // unix seconds of the last crawl, 0 = unknown
}

// NewSite serves ix.
func NewSite(ix *Index) *Site {
	s := &Site{}
	s.SetIndex(ix, time.Time{})
	return s
}

// SetIndex replaces the served index; at is when it was crawled (zero: unknown).
func (s *Site) SetIndex(ix *Index, at time.Time) {
	if ix == nil {
		ix = NewIndex()
	}
	s.idx.Store(ix)
	if !at.IsZero() {
		s.crawled.Store(at.Unix())
	}
}

// result is one hit as the site shows it in every format.
type result struct {
	Title     string  `json:"title"`
	URL       string  `json:"url"`
	Snippet   string  `json:"snippet"`
	Server    string  `json:"server"`     // 52-char host id the SRN handshake authenticated when the page was fetched
	ServerHex string  `json:"server_hex"` // the same id in hex
	Signed    bool    `json:"signed"`     // the page's Srn-Content-Sig verified when it was crawled
	Score     float64 `json:"score"`
	terms     []string
}

// Handle is the web.App.
func (s *Site) Handle(r *web.Request) *web.Reply {
	u, err := url.ParseRequestURI(r.Target)
	if err != nil {
		return textReply(400, "bad request\n")
	}
	q := u.Query()
	query := strings.TrimSpace(q.Get("q"))
	if len(query) > maxQuery {
		query = strings.ToValidUTF8(query[:maxQuery], "")
	}
	start, _ := strconv.Atoi(q.Get("start"))
	start = min(max(start, 0), maxStart)
	ix := s.idx.Load()
	switch u.Path {
	case web.ManifestPath: // a search engine's pages are not content: other crawlers (and ours) skip them
		return &web.Reply{Code: 200, ContentType: "application/json", Body: []byte(`{"srn_agent": 1, "name": "` + siteTitle + `", "index": false, "pages": []}` + "\n")}
	case "/search.json":
		res, total := s.run(ix, query, start)
		b, _ := json.MarshalIndent(map[string]any{"query": query, "start": start, "total": total, "indexed_pages": ix.Len(), "results": nonNil(res)}, "", "  ")
		return &web.Reply{Code: 200, ContentType: "application/json", Body: append(b, '\n')}
	case "/":
	default:
		return &web.Reply{Code: 404, ContentType: "text/html; charset=utf-8", Body: []byte(page("Not found", "<h1>Not found</h1>\n<p>This search site has a results page at <a href=\"/\">/</a> and a JSON API at <code>/search.json?q=</code>.</p>\n"))}
	}
	res, total := s.run(ix, query, start)
	switch web.Negotiate(q.Get("format"), r.Header.Values("Accept")) {
	case "md":
		return &web.Reply{Code: 200, ContentType: "text/markdown; charset=utf-8", Body: []byte(s.markdown(ix, query, start, total, res)), Vary: true, NoIndex: true}
	case "txt":
		return &web.Reply{Code: 200, ContentType: "text/plain; charset=utf-8", Body: []byte(web.MarkdownToText(s.markdown(ix, query, start, total, res))), Vary: true, NoIndex: true}
	}
	return &web.Reply{Code: 200, ContentType: "text/html; charset=utf-8", Body: []byte(s.html(ix, query, start, total, res)), Vary: true, NoIndex: true}
}

func (s *Site) run(ix *Index, query string, start int) ([]result, int) {
	if query == "" {
		return nil, 0
	}
	hits := ix.Search(query, maxHits)
	total := len(hits)
	if start >= total {
		return nil, total
	}
	hits = hits[start:min(total, start+pageSize)]
	out := make([]result, 0, len(hits))
	for _, h := range hits {
		if !strings.HasPrefix(h.Doc.URL, "srn://") { // only srn:// links are ever shown
			continue
		}
		r := result{Title: h.Doc.Title, URL: h.Doc.URL, Snippet: cleanSnippet(h.Snippet), ServerHex: h.Doc.ServerID, Signed: h.Doc.Signed, Score: h.Score, terms: h.Terms}
		if id, err := ident.ParseID(h.Doc.ServerID); err == nil {
			r.Server = web.HostID(id)
		}
		if r.Title == "" {
			r.Title = r.URL
		}
		out = append(out, r)
	}
	return out, total
}

// linkNote is the " <srn://…>" the text form writes after link text.
var linkNote = regexp.MustCompile(`\s*<srn://[^<>\s]*>`)

// cleanSnippet drops link notes and collapses whitespace for display.
func cleanSnippet(s string) string {
	return strings.Join(strings.Fields(linkNote.ReplaceAllString(s, "")), " ")
}

func nonNil(r []result) []result {
	if r == nil {
		return []result{}
	}
	return r
}

func textReply(code int, s string) *web.Reply {
	return &web.Reply{Code: code, ContentType: "text/plain; charset=utf-8", Body: []byte(s)}
}

const style = `:root { --bg:#fff; --fg:#111; --mut:#666; --link:#0000ee; --vis:#551a8b; --rule:#bbb; }
@media (prefers-color-scheme: dark) {
  :root { --bg:#111; --fg:#e6e6e6; --mut:#999; --link:#7aa7ff; --vis:#c29bff; --rule:#444; }
}
html { background:var(--bg); color:var(--fg); }
body { margin:0 auto; max-width:40rem; padding:40px 16px 56px; font:17px/1.55 ui-serif, Georgia, "Times New Roman", serif; }
h1 { font-size:1.7em; margin:0 0 .6em; line-height:1.2; }
h2 { font-size:1.2em; margin:2em 0 .5em; }
p, ol, ul { margin:0 0 1em; }
ol, ul { padding-left:1.4em; }
li { margin-bottom:1.3em; }
a { color:var(--link); }
a:visited { color:var(--vis); }
code { font:.82em/1.4 ui-monospace, Menlo, Consolas, monospace; }
.url, .key { word-break:break-all; }
.small { font-size:.88em; color:var(--mut); }
form { margin:0 0 1.6em; }
input[type=search] { font:inherit; width:min(100%, 26rem); padding:.15em .3em; box-sizing:border-box; }
button { font:inherit; }
hr { border:0; border-top:1px solid var(--rule); margin:2.2em 0; }`

func page(title, body string) string {
	return "<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
		"<meta name=\"color-scheme\" content=\"light dark\">\n<meta name=\"robots\" content=\"noindex\">\n<title>" + html.EscapeString(title) + "</title>\n<style>\n" + style + "\n</style>\n</head>\n<body>\n" + body + "</body>\n</html>\n"
}

// form submits to the current page (no action), so it works at srn://search.site/
// and through the bridge's path form alike.
func form(query string) string {
	return "<form method=\"get\" role=\"search\">\n<input type=\"search\" name=\"q\" value=\"" + html.EscapeString(query) +
		"\" aria-label=\"Search words\" maxlength=\"200\"> <button type=\"submit\">Search</button>\n</form>\n"
}

func (s *Site) html(ix *Index, query string, start, total int, res []result) string {
	var b strings.Builder
	if query == "" {
		b.WriteString("<h1>" + siteTitle + "</h1>\n")
		b.WriteString("<p>This page searches the sites on the SRN test network. It reads each site over SRN, checks which server answered, and keeps a copy of the text.</p>\n")
		b.WriteString(form(""))
		s.siteList(&b, ix)
		b.WriteString("<hr>\n<p class=\"small\">For programs: <code>/search.json?q=words</code>. For agents: <code>/?q=words&amp;format=md</code> or send <code>Accept: text/markdown</code>.</p>\n")
		return page(siteTitle, b.String())
	}
	b.WriteString("<h1><a href=\"?\" style=\"color:inherit;text-decoration:none\">" + siteTitle + "</a></h1>\n")
	b.WriteString(form(query))
	switch {
	case total == 0:
		fmt.Fprintf(&b, "<p>No pages match <b>%s</b>. The index holds %d pages.</p>\n", html.EscapeString(query), ix.Len())
	case len(res) == 0:
		fmt.Fprintf(&b, "<p>No more results. <a href=\"?q=%s\">Back to the first page</a>.</p>\n", url.QueryEscape(query))
	default:
		fmt.Fprintf(&b, "<p class=\"small\">Results %d&ndash;%d of %d for <b>%s</b>.</p>\n<ol start=\"%d\">\n", start+1, start+len(res), total, html.EscapeString(query), start+1)
		for _, r := range res {
			b.WriteString("<li><a href=\"" + html.EscapeString(r.URL) + "\">" + html.EscapeString(r.Title) + "</a><br>\n")
			b.WriteString("<span class=\"small url\">" + html.EscapeString(r.URL) + "</span><br>\n")
			if r.Snippet != "" {
				b.WriteString(highlight(r.Snippet, r.terms) + "<br>\n")
			}
			sig := "page signature checked"
			if !r.Signed {
				sig = "page not signed (older server)"
			}
			b.WriteString("<span class=\"small\">server key <code class=\"key\">" + html.EscapeString(r.Server) + "</code> &middot; " + sig + "</span></li>\n")
		}
		b.WriteString("</ol>\n")
		var nav []string
		if start > 0 {
			nav = append(nav, fmt.Sprintf("<a href=\"?q=%s&amp;start=%d\">Previous</a>", url.QueryEscape(query), max(0, start-pageSize)))
		}
		if start+len(res) < total && start+pageSize <= maxStart {
			nav = append(nav, fmt.Sprintf("<a href=\"?q=%s&amp;start=%d\">Next</a>", url.QueryEscape(query), start+pageSize))
		}
		if len(nav) > 0 {
			b.WriteString("<p>" + strings.Join(nav, " &middot; ") + "</p>\n")
		}
	}
	b.WriteString("<hr>\n<p class=\"small\">The server key is the one the SRN handshake proved when the page was read. <a href=\"?q=" +
		url.QueryEscape(query) + "&amp;format=md\">These results as Markdown</a>.</p>\n")
	return page(query+" - "+siteTitle, b.String())
}

// siteList shows the sites in the index with their page counts.
func (s *Site) siteList(b *strings.Builder, ix *Index) {
	type site struct {
		key, server string
		pages       int
	}
	by := map[string]*site{}
	for _, d := range ix.Docs() {
		st := by[d.Site]
		if st == nil {
			st = &site{key: d.Site}
			if id, err := ident.ParseID(d.ServerID); err == nil {
				st.server = web.HostID(id)
			}
			by[d.Site] = st
		}
		st.pages++
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	when := ""
	if t := s.crawled.Load(); t > 0 {
		when = ", read " + time.Unix(t, 0).UTC().Format("2 January 2006 at 15:04 UTC")
	}
	fmt.Fprintf(b, "<h2>Sites in the index</h2>\n<p class=\"small\">%d pages from %d sites%s.</p>\n", ix.Len(), len(keys), when)
	if len(keys) == 0 {
		b.WriteString("<p>The index is empty. Run <code>srn search -crawl</code> to fill it.</p>\n")
		return
	}
	b.WriteString("<ul>\n")
	for _, k := range keys {
		st := by[k]
		href := "srn://" + k + "/"
		fmt.Fprintf(b, "<li style=\"margin-bottom:.4em\"><a href=\"%s\">%s</a> &ndash; %d %s<br><span class=\"small\">server key</span> <code class=\"key\">%s</code></li>\n",
			html.EscapeString(href), html.EscapeString(href), st.pages, plural(st.pages, "page", "pages"), html.EscapeString(st.server))
	}
	b.WriteString("</ul>\n")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// highlight HTML-escapes text and puts the words that match a query term in <b>.
func highlight(text string, terms []string) string {
	want := map[string]bool{}
	for _, t := range terms {
		want[t] = true
	}
	var b strings.Builder
	rs := []rune(text)
	for i := 0; i < len(rs); {
		j := i
		for j < len(rs) && (unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) {
			j++
		}
		if j > i {
			w := string(rs[i:j])
			if want[strings.ToLower(w)] {
				b.WriteString("<b>" + html.EscapeString(w) + "</b>")
			} else {
				b.WriteString(html.EscapeString(w))
			}
			i = j
			continue
		}
		b.WriteString(html.EscapeString(string(rs[i])))
		i++
	}
	return b.String()
}

// markdown renders results for agents. Titles and snippets are escaped so a
// page cannot add structure (links, headings) to the results.
func (s *Site) markdown(ix *Index, query string, start, total int, res []result) string {
	var b strings.Builder
	if query == "" {
		fmt.Fprintf(&b, "# %s\n\nSearch the SRN test network: GET /?q=words&format=md (Markdown), /?q=words (HTML), /search.json?q=words (JSON).\n\nThe index holds %d pages.\n", siteTitle, ix.Len())
		return b.String()
	}
	fmt.Fprintf(&b, "# Search: %s\n\n", mdEscape(query))
	if len(res) == 0 {
		fmt.Fprintf(&b, "No results (%d matching pages, %d pages indexed).\n", total, ix.Len())
		return b.String()
	}
	fmt.Fprintf(&b, "Results %d-%d of %d.\n\n", start+1, start+len(res), total)
	for i, r := range res {
		sig := "signed"
		if !r.Signed {
			sig = "unsigned"
		}
		u := strings.NewReplacer("<", "%3C", ">", "%3E").Replace(r.URL)
		fmt.Fprintf(&b, "%d. [%s](<%s>)\n   <%s>\n", start+i+1, mdEscape(r.Title), u, u)
		if r.Snippet != "" {
			fmt.Fprintf(&b, "   %s\n", mdEscape(r.Snippet))
		}
		fmt.Fprintf(&b, "   server: %s (%s)\n\n", r.Server, sig)
	}
	if start+len(res) < total && start+pageSize <= maxStart {
		fmt.Fprintf(&b, "Next page: /?q=%s&start=%d&format=md\n", url.QueryEscape(query), start+pageSize)
	}
	return b.String()
}

// mdEscape puts a backslash before every Markdown-significant character and
// flattens newlines.
func mdEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case strings.ContainsRune("\\`*_{}[]()<>#+-.!|~", r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
