package web

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Page struct {
	Title, Description, Markdown, Text string
	Links                              []string
	NoIndex                            bool
}

// Bound both source bytes and markup expansion. A pathological document may
// yield a prefix, just as a document longer than the input limit does.
const (
	maxPageBytes = 8 << 20
	maxPageNodes = 64 << 10
	maxPageDepth = 96
	maxLinkBytes = 8192
)

func resolvePageLink(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if len(ref) > maxLinkBytes || len(base) > maxLinkBytes {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if !u.IsAbs() {
		b, err := url.Parse(base)
		if err != nil || b.Scheme != "srn" || b.Host == "" {
			return ""
		}
		u = b.ResolveReference(u)
	}
	switch u.Scheme {
	case "srn":
		if _, err := ParseURL(u.String()); err != nil {
			return ""
		}
	case "http", "https":
		if u.Host == "" {
			return ""
		}
	case "mailto":
		if u.Opaque == "" {
			return ""
		}
	default:
		return ""
	}
	return u.String()
}

// ResolveSRN returns the address a fetch would use (fragments stay local).
func ResolveSRN(base, ref string) string {
	u, _, _ := strings.Cut(resolvePageLink(base, ref), "#")
	if !strings.HasPrefix(u, "srn://") {
		return ""
	}
	return u
}

type htmlNode struct {
	tag, text string
	attr      map[string]string
	children  []*htmlNode
}

func tagIn(tag, set string) bool { return tag != "" && strings.Contains(set, " "+tag+" ") }

const voidTags = " area base br col embed hr img input link meta param source track wbr "
const dropTags = " script style noscript template svg canvas iframe object nav footer form button input select textarea "

func (n *htmlNode) dropped() bool {
	_, hidden := n.attr["hidden"]
	return hidden || strings.EqualFold(n.attr["aria-hidden"], "true") || tagIn(n.tag, dropTags)
}
func alpha(c byte) bool    { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func tagSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' || c == '\r' || c == '\f' }

// Find the closing bracket without mistaking a quoted '>' for the end.
func tagEnd(s string) int {
	var quote byte
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return i
		case c == '<':
			return -i
		}
	}
	return -len(s)
}
func parseAttrs(s string) map[string]string {
	var attrs map[string]string
	for len(s) > 0 {
		i := 0
		for i < len(s) && !tagSpace(s[i]) && s[i] != '=' && s[i] != '/' {
			i++
		}
		if i == 0 {
			s = s[1:]
			continue
		}
		key := strings.ToLower(s[:i])
		s = strings.TrimLeft(s[i:], " \r\n\t\f")
		val := ""
		if strings.HasPrefix(s, "=") {
			s = strings.TrimLeft(s[1:], " \r\n\t\f")
			if len(s) > 0 && (s[0] == '"' || s[0] == '\'') {
				end := strings.IndexByte(s[1:], s[0])
				if end < 0 {
					break
				}
				val, s = s[1:end+1], s[end+2:]
			} else {
				i = 0
				for i < len(s) && !tagSpace(s[i]) {
					i++
				}
				val, s = s[:i], s[i:]
			}
		}
		if tagIn(key, " hidden aria-hidden href src alt name content colspan rowspan ") {
			if attrs == nil {
				attrs = make(map[string]string)
			}
			if _, seen := attrs[key]; !seen {
				attrs[key] = html.UnescapeString(val)
			}
		}
	}
	return attrs
}

var rawEnd = map[string]*regexp.Regexp{
	"script":   regexp.MustCompile("(?i)</script[[:space:]]*>"),
	"style":    regexp.MustCompile("(?i)</style[[:space:]]*>"),
	"textarea": regexp.MustCompile("(?i)</textarea[[:space:]]*>"),
	"iframe":   regexp.MustCompile("(?i)</iframe[[:space:]]*>"),
}

// Build only a bounded tree. Never treat a delimiter inside raw script or
// style text as a real element. Missing ends are closed at EOF.
func htmlTree(s string) *htmlNode {
	root := new(htmlNode)
	stack := []*htmlNode{root}
	closeTag := func(tag, barriers string) {
		for i := len(stack) - 1; i > 0; i-- {
			if stack[i].tag == tag {
				stack = stack[:i]
				return
			}
			if tagIn(stack[i].tag, barriers) {
				return
			}
		}
	}
	for nodes := 0; len(s) > 0 && nodes < maxPageNodes && len(stack) <= maxPageDepth; nodes++ {
		parent := stack[len(stack)-1]
		addText := func(t string) {
			parent.children = append(parent.children, &htmlNode{text: t})
		}
		if s[0] != '<' {
			end := strings.IndexByte(s, '<')
			if end < 0 {
				end = len(s)
			}
			addText(html.UnescapeString(s[:end]))
			s = s[end:]
			continue
		}
		if strings.HasPrefix(s, "<!--") {
			_, tail, ok := strings.Cut(s[4:], "-->")
			if !ok {
				break
			}
			s = tail
			continue
		}
		if strings.HasPrefix(s, "<![CDATA[") {
			literal, tail, _ := strings.Cut(s[9:], "]]>")
			addText(literal)
			s = tail
			continue
		}
		closing := strings.HasPrefix(s, "</")
		start := 1
		if closing {
			start++
		}
		if len(s) <= start || (!alpha(s[start]) && s[start] != '!' && s[start] != '?') {
			addText("<")
			s = s[1:]
			continue
		}
		end := tagEnd(s)
		if end < 0 {
			addText(html.UnescapeString(s[:-end]))
			s = s[-end:]
			continue
		}
		inside := s[start:end]
		s = s[end+1:]
		if inside[0] == '!' || inside[0] == '?' {
			continue
		}
		i := 0
		for i < len(inside) && !tagSpace(inside[i]) && inside[i] != '/' {
			i++
		}
		tag := strings.ToLower(inside[:i])
		if closing {
			closeTag(tag, "")
			continue
		}
		if parent.tag == "head" && !tagIn(tag, " base link meta title script style noscript template ") {
			closeTag("head", "")
		}
		switch tag {
		case "body":
			closeTag("head", "")
		case "p":
			closeTag("p", " table ")
		case "li":
			closeTag("li", " ul ol ")
		case "tr":
			closeTag("tr", " table ")
		case "th", "td":
			closeTag("td", " tr table ")
			closeTag("th", " tr table ")
		}
		n := &htmlNode{tag: tag, attr: parseAttrs(inside[i:])}
		parent = stack[len(stack)-1]
		parent.children = append(parent.children, n)
		if re := rawEnd[tag]; re != nil {
			end := re.FindStringIndex(s)
			if end == nil {
				break
			}
			s = s[end[1]:]
			continue
		}
		selfClosingSVG := tag == "svg" && strings.HasSuffix(inside, "/")
		if !tagIn(tag, voidTags) && !selfClosingSVG {
			stack = append(stack, n)
		}
	}
	return root
}

func nodeText(n *htmlNode) string {
	var b strings.Builder
	var walk func(*htmlNode)
	walk = func(n *htmlNode) {
		if n.dropped() {
			return
		}
		b.WriteString(n.text)
		if n.tag == "br" {
			b.WriteByte('\n')
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
func words(s string) string { return strings.Join(strings.Fields(s), " ") }

type linkSet struct {
	seen  map[string]bool
	links []string
	bytes int
}

func (l *linkSet) add(s string) {
	s, _, _ = strings.Cut(s, "#")
	if !strings.HasPrefix(s, "srn://") || l.seen[s] || l.bytes+len(s) > maxPageBytes {
		return
	}
	if l.seen == nil {
		l.seen = make(map[string]bool)
	}
	l.seen[s] = true
	l.links = append(l.links, s)
	l.bytes += len(s)
}

type htmlPage struct {
	Page
	base      string
	baseSet   bool
	h1        string
	links     linkSet
	body      mdWriter
	leadingH1 string
}

// Metadata is read before rendering so the first valid base applies to the whole page.
func (p *htmlPage) metadata(n *htmlNode) {
	if n.dropped() {
		return
	}
	switch n.tag {
	case "title":
		if p.Title == "" {
			p.Title = words(nodeText(n))
		}
		return
	case "h1":
		if p.h1 == "" {
			p.h1 = words(nodeText(n))
		}
	case "base":
		if href, ok := n.attr["href"]; ok && !p.baseSet {
			if base := ResolveSRN(p.base, href); base != "" {
				p.base = base
				p.baseSet = true
			}
		}
	case "meta":
		switch strings.ToLower(n.attr["name"]) {
		case "description":
			if p.Description == "" {
				p.Description = words(n.attr["content"])
			}
		case "robots":
			for _, v := range strings.FieldsFunc(n.attr["content"], func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
				if strings.EqualFold(v, "noindex") || strings.EqualFold(v, "none") {
					p.NoIndex = true
				}
			}
		}
	}
	for _, c := range n.children {
		p.metadata(c)
	}
}

// Delay spaces and block boundaries until actual content follows.
type mdWriter struct {
	b      bytes.Buffer
	breaks int
	space  bool
}

func (w *mdWriter) boundary(n int) { w.breaks = max(w.breaks, n); w.space = false }
func (w *mdWriter) emit(s string) {
	if s == "" || w.b.Len() >= maxPageBytes {
		return
	}
	if w.b.Len() > 0 {
		if w.breaks > 0 {
			w.b.WriteString(strings.Repeat("\n", w.breaks))
		} else if w.space {
			w.b.WriteByte(' ')
		}
	}
	w.b.WriteString(s[:min(len(s), max(0, maxPageBytes-w.b.Len()))])
	w.breaks = 0
	w.space = false
}

var inlineEscape = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]", "<", "\\<", "|", "\\|", "~", "\\~")
var numberedStart = regexp.MustCompile(`^[0-9]{1,9}[.)]( |$)`)

func escapedText(s string, lineStart bool) string {
	s = inlineEscape.Replace(s)
	if lineStart && s != "" {
		if strings.ContainsRune("#+->=", rune(s[0])) {
			return "\\" + s
		}
		if at := numberedStart.FindStringIndex(s); at != nil {
			i := strings.IndexAny(s, ".)")
			return s[:i] + "\\" + s[i:]
		}
	}
	return s
}
func (w *mdWriter) text(s string) {
	if s == "" {
		return
	}
	first, _ := utf8.DecodeRuneInString(s)
	if unicode.IsSpace(first) {
		w.space = true
	}
	lineStart := w.breaks > 0 || w.b.Len() == 0
	w.emit(escapedText(words(s), lineStart))
	last, _ := utf8.DecodeLastRuneInString(s)
	if unicode.IsSpace(last) {
		w.space = true
	}
}
func backticks(s string, minimum int) string {
	longest, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(minimum, longest+1))
}

var escapeDestination = strings.NewReplacer("(", "%28", ")", "%29", "\\", "%5C", "<", "%3C", ">", "%3E")

func (p *htmlPage) children(w *mdWriter, n *htmlNode, depth int) {
	for _, c := range n.children {
		if w.b.Len() >= maxPageBytes {
			break
		}
		p.render(w, c, depth)
	}
}
func (p *htmlPage) render(w *mdWriter, n *htmlNode, depth int) {
	if n.dropped() || n.tag == "head" || n.tag == "title" {
		return
	}
	switch n.tag {
	case "":
		w.text(n.text)
	case "h1", "h2", "h3", "h4", "h5", "h6":
		if n.tag == "h1" && w == &p.body && p.leadingH1 == "" { // first h1 anywhere in the body
			p.leadingH1 = words(nodeText(n))
		}
		w.boundary(2)
		w.emit(strings.Repeat("#", int(n.tag[1]-'0')))
		w.space = true
		p.children(w, n, depth)
		w.boundary(2)
	case "br":
		w.boundary(1)
	case "hr":
		w.boundary(2)
		w.emit("---")
		w.boundary(2)
	case "pre":
		code := nodeText(n)
		fence := backticks(code, 3)
		w.boundary(2)
		w.emit(fence + "\n" + strings.TrimSuffix(code, "\n") + "\n" + fence)
		w.boundary(2)
	case "code":
		code := words(nodeText(n))
		fence := backticks(code, 1)
		if strings.HasPrefix(code, "`") || strings.HasSuffix(code, "`") {
			code = " " + code + " "
		}
		w.emit(fence + code + fence)
	case "b", "strong", "i", "em", "a":
		before, after := "*", "*"
		if n.tag == "b" || n.tag == "strong" {
			before, after = "**", "**"
		}
		if n.tag == "a" {
			href, ok := n.attr["href"]
			u := resolvePageLink(p.base, href)
			if !ok || u == "" {
				p.children(w, n, depth)
				return
			}
			p.links.add(u)
			before, after = "[", "]("+escapeDestination.Replace(u)+")"
		}
		w.emit(before)
		p.children(w, n, depth)
		w.space = false
		w.emit(after)
	case "img":
		alt := words(n.attr["alt"])
		if src := n.attr["src"]; alt != "" && src != "" {
			if u := resolvePageLink(p.base, src); u != "" {
				w.emit("![" + escapedText(alt, false) + "](" + escapeDestination.Replace(u) + ")")
			}
		}
	case "ul", "ol":
		sep := 2
		if depth > 0 {
			sep = 1
		}
		w.boundary(sep)
		for _, li := range n.children {
			if li.tag != "li" || li.dropped() {
				continue
			}
			w.boundary(1)
			bullet := "-"
			if n.tag == "ol" {
				bullet = "1."
			}
			w.emit(strings.Repeat("  ", depth) + bullet)
			w.space = true
			for i, child := range li.children {
				if i == 0 && child.tag == "p" && !child.dropped() {
					p.children(w, child, depth+1)
				} else {
					p.render(w, child, depth+1)
				}
			}
		}
		w.boundary(sep)
	case "blockquote":
		var sub mdWriter
		p.children(&sub, n, depth)
		w.boundary(2)
		w.emit("> " + strings.ReplaceAll(sub.b.String(), "\n", "\n> "))
		w.boundary(2)
	case "table":
		p.table(w, n)
	case "p", "div", "article", "section", "main", "header", "aside", "dl", "dt", "dd", "figure", "figcaption":
		w.boundary(2)
		p.children(w, n, depth)
		w.boundary(2)
	default:
		p.children(w, n, depth)
	}
}

func (p *htmlPage) table(w *mdWriter, n *htmlNode) {
	complex := complexTable(n)
	first := true
	w.boundary(2)
	var walk func(*htmlNode)
	walk = func(x *htmlNode) {
		if x.dropped() || w.b.Len() >= maxPageBytes {
			return
		}
		if x.tag == "tr" {
			count := 0
			for _, c := range x.children {
				if (c.tag != "td" && c.tag != "th") || c.dropped() {
					continue
				}
				if w.b.Len() >= maxPageBytes {
					break
				}
				if count > 0 {
					w.emit(" | ")
				} else if !complex {
					w.emit("| ")
				}
				var cell mdWriter
				p.children(&cell, c, 0)
				w.emit(words(cell.b.String()))
				count++
			}
			if count > 0 {
				if complex {
					w.boundary(2)
				} else {
					w.emit(" |")
					w.boundary(1)
					if first {
						w.emit("|" + strings.Repeat(" --- |", count))
						w.boundary(1)
					}
				}
				first = false
			}
			return
		}
		for _, c := range x.children {
			walk(c)
		}
	}
	walk(n)
	w.boundary(2)
}
func complexTable(n *htmlNode) bool {
	for _, c := range n.children {
		_, rs := c.attr["rowspan"]
		_, cs := c.attr["colspan"]
		if !c.dropped() && (rs || cs || c.tag == "table" || complexTable(c)) {
			return true
		}
	}
	return false
}

func ConvertHTML(input []byte, pageURL string) *Page {
	tree := htmlTree(string(input[:min(len(input), maxPageBytes)]))
	p := htmlPage{base: pageURL}
	p.metadata(tree)
	if p.Title == "" {
		p.Title = p.h1
	}
	p.children(&p.body, tree, 0)
	md := p.body.b.String()
	if p.Title != "" && p.leadingH1 != p.Title {
		md = "# " + escapedText(p.Title, false) + "\n\n" + md
	}
	md = strings.ToValidUTF8(md[:min(len(md), maxPageBytes)], "�")
	if len(md) > maxPageBytes {
		end := maxPageBytes
		for !utf8.RuneStart(md[end]) {
			end--
		}
		md = md[:end]
	}
	p.Markdown = strings.TrimRight(md, "\n") + "\n"
	p.Text = MarkdownToText(p.Markdown)
	p.Links = p.links.links
	return &p.Page
}

// Inline tokens in the subset emitted above and in site-authored Markdown.
// Backslash escapes and code spans consume their contents before link discovery.
var inlineToken = regexp.MustCompile(`\\[[:punct:]]|!?\[((?:\\.|[^\[\]\\])*)\]\(\s*<?((?:\\.|[^()<>[:space:]\\]|\([^()[:space:]]*\))*)>?\s*\)|<(srn://[^<>[:space:]]+)>|\*+|_+|` + "\x60+")
var tableSeparator = regexp.MustCompile(`^\|?(?: *:?-{3,}:? *\|)+ *:?-*:?(?: *\|)?$`)

func plainInline(s string, link func(string)) string {
	var out bytes.Buffer
	type span struct{ pos, size int }
	var removed []span
	open := map[byte][]span{}
	// A missing closing code delimiter must not repeatedly rescan a long line.
	var ticks map[int][]int
	for pos := 0; pos < len(s); {
		ix := inlineToken.FindStringSubmatchIndex(s[pos:])
		if ix == nil {
			out.WriteString(s[pos:])
			break
		}
		start, end := pos+ix[0], pos+ix[1]
		out.WriteString(s[pos:start])
		token := s[start:end]
		switch {
		case token[0] == '\\':
			out.WriteString(token[1:])
		case ix[2] >= 0:
			label := s[pos+ix[2] : pos+ix[3]]
			dest := s[pos+ix[4] : pos+ix[5]]
			if link != nil && token[0] != '!' {
				link(dest)
			}
			out.WriteString(plainInline(label, nil))
			if token[0] != '!' && dest != "" {
				out.WriteString(" <" + dest + ">")
			}
		case ix[6] >= 0:
			dest := s[pos+ix[6] : pos+ix[7]]
			if link != nil {
				link(dest)
			}
			out.WriteString(dest)
		case token[0] == '`':
			if ticks == nil {
				ticks = make(map[int][]int)
				for i := start; i < len(s); {
					if s[i] != '`' {
						i++
						continue
					}
					j := i + 1
					for j < len(s) && s[j] == '`' {
						j++
					}
					ticks[j-i] = append(ticks[j-i], i)
					i = j
				}
			}
			places := ticks[len(token)]
			for len(places) > 0 && places[0] < end {
				places = places[1:]
			}
			ticks[len(token)] = places
			if len(places) == 0 {
				out.WriteString(token)
			} else {
				literal := s[end:places[0]]
				if strings.HasPrefix(literal, " ") && strings.HasSuffix(literal, " ") && strings.TrimSpace(literal) != "" {
					literal = literal[1 : len(literal)-1]
				}
				out.WriteString(literal)
				end = places[0] + len(token)
			}
		default:
			before, _ := utf8.DecodeLastRuneInString(s[:start])
			after, _ := utf8.DecodeRuneInString(s[end:])
			word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
			withinWord := token[0] == '_' && word(before) && word(after)
			marker := token[0]
			stack := open[marker]
			if !withinWord && start > 0 && !unicode.IsSpace(before) {
				for len(stack) > 0 && len(token) > 0 {
					last := &stack[len(stack)-1]
					n := min(last.size, len(token))
					last.size -= n
					removed = append(removed, span{last.pos + last.size, n})
					token = token[n:]
					if last.size == 0 {
						stack = stack[:len(stack)-1]
					}
				}
			}
			if len(token) > 0 {
				if !withinWord && end < len(s) && !unicode.IsSpace(after) {
					stack = append(stack, span{out.Len(), len(token)})
				}
				out.WriteString(token)
			}
			open[marker] = stack
		}
		pos = end
	}
	if len(removed) == 0 {
		return out.String()
	}
	// Mark only matched opening delimiters. Preserve literal input NULs.
	raw := out.Bytes()
	skip := make([]bool, len(raw))
	for _, r := range removed {
		for i := 0; i < r.size; i++ {
			skip[r.pos+i] = true
		}
	}
	j := 0
	for i, b := range raw {
		if !skip[i] {
			raw[j] = b
			j++
		}
	}
	return string(raw[:j])
}

// scanMarkdown drives both plain text rendering and discovery so code examples
// remain literal and cannot become page titles or links.
func scanMarkdown(md string, link func(string)) (title, text string) {
	var out strings.Builder
	var fence string
	fenceQuotes := 0
	prevBlank, inCode, inList := true, false, false // indented code starts after a blank line
	listContent := 0                                // inside a list, code needs 4 columns past the item's content
	for line := range strings.SplitAfterSeq(md, "\n") {
		line, nl := strings.CutSuffix(line, "\n")
		blank := strings.TrimSpace(line) == ""
		expanded := strings.ReplaceAll(line, "\t", "    ")
		indent := len(expanded) - len(strings.TrimLeft(expanded, " "))
		indented := indent >= 4
		codeAt := 4
		if inList {
			codeAt = listContent + 4
		}
		if fence == "" && !blank && indent >= codeAt && (inCode || prevBlank) {
			inCode, prevBlank = true, false // an indented code block: text, never links
			out.WriteString(strings.TrimSpace(line))
			if nl {
				out.WriteByte('\n')
			}
			continue
		}
		if !blank {
			inCode = false
			if t := strings.TrimLeft(expanded, " "); listItem.MatchString(t) {
				inList = true
				m := listItem.FindStringSubmatch(t)
				listContent = indent + len(m[1]) + 1
			} else if !indented {
				inList = false // a paragraph at the margin ends the list
			}
		}
		prevBlank = blank
		// A quote can contain a fenced block too.
		quotes := 0
		for strings.HasPrefix(line, "> ") && (fence == "" || quotes < fenceQuotes) {
			line = line[2:]
			quotes++
		}
		if m := refDefinition.FindStringSubmatch(line); fence == "" && m != nil {
			if link != nil { // [label]: url — a reference link's target
				link(strings.Trim(m[1], "<>"))
			}
			continue
		}
		clean := strings.TrimSpace(line)
		prefix := ""
		if clean != "" && (clean[0] == '`' || clean[0] == '~') {
			i := 0
			for i < len(clean) && clean[i] == clean[0] {
				i++
			}
			if i >= 3 {
				prefix = clean[:i]
			}
		}
		if fence != "" {
			if strings.HasPrefix(prefix, fence) && clean == prefix {
				fence = ""
				continue
			}
			out.WriteString(line)
		} else {
			if prefix != "" {
				fence = prefix
				fenceQuotes = quotes
				continue
			}
			indent := len(line) - len(strings.TrimLeft(line, " "))
			body := line[indent:]
			hashes := len(body) - len(strings.TrimLeft(body, "#"))
			switch {
			case hashes >= 1 && hashes <= 6 && len(body) > hashes && (body[hashes] == ' ' || body[hashes] == '\t'):
				body = strings.TrimSpace(body[hashes:])
				if i := len(strings.TrimRight(body, "#")); i > 0 && i < len(body) && body[i-1] == ' ' {
					body = strings.TrimSpace(body[:i])
				}
				if hashes == 1 && title == "" {
					title = plainInline(body, nil)
				}
			case body == "---" || tableSeparator.MatchString(body):
				continue
			case strings.HasPrefix(body, "| ") && strings.HasSuffix(body, " |"):
				body = strings.TrimSuffix(strings.TrimPrefix(body, "| "), " |")
			case numberedStart.MatchString(body):
				i := strings.IndexAny(body, ".)")
				body = "- " + strings.TrimLeft(body[i+1:], " ")
			case strings.HasPrefix(body, "* ") || strings.HasPrefix(body, "+ "):
				body = "- " + body[2:]
			}
			out.WriteString(line[:indent])
			out.WriteString(plainInline(body, link))
		}
		if nl {
			out.WriteByte('\n')
		}
	}
	return title, out.String()
}

// listItem starts a Markdown list item.
var listItem = regexp.MustCompile(`^([-*+]|\d{1,9}[.)])( |$)`)

// refDefinition is a Markdown link reference definition: [label]: url "title".
var refDefinition = regexp.MustCompile(`^ {0,3}\[[^\]^][^\]]*\]:\s*(<[^>\s]*>|\S+)`) // not [^1]: footnotes

func MarkdownToText(md string) string {
	_, text := scanMarkdown(md, nil)
	return text
}

func ParseMarkdown(md string, pageURL string) *Page {
	var found linkSet
	title, text := scanMarkdown(md, func(ref string) { found.add(ResolveSRN(pageURL, ref)) })
	return &Page{Title: title, Markdown: md, Text: text, Links: found.links}
}
