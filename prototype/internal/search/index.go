// Package search indexes the text served by SRN sites.
package search

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"srn/internal/ident"
	"srn/internal/web"
)

type Doc struct {
	URL         string    `json:"url"`
	Site        string    `json:"site"`
	ServerID    string    `json:"server_id"`
	Title       string    `json:"title"`
	Text        string    `json:"text"`
	ContentType string    `json:"content_type"`
	ContentSig  string    `json:"content_sig,omitempty"`
	Signed      bool      `json:"signed"`
	Converted   string    `json:"converted"`
	Fetched     time.Time `json:"fetched"`
	// Proof keeps what Srn-Content-Sig covers, so a signed result can be
	// checked again later by anyone (web.VerifyContent); signed docs only.
	Proof *Proof `json:"proof,omitempty"`
}

// Proof is a served response as signed: with Doc.ContentType and
// Doc.ContentSig it is everything web.VerifyContent needs.
type Proof struct {
	Target string `json:"target"` // request target the signature covers
	Status int    `json:"status"`
	Body   []byte `json:"body"` // the exact bytes served
	Cert   []byte `json:"cert"` // the handshake session certificate (ident.SessionCert encoding)
}

// Verify checks a signed doc's proof: the signature over the stored response,
// by the stored certificate, of the doc's server id.
func (d *Doc) Verify() error {
	if d.Proof == nil || d.ContentSig == "" {
		return errors.New("search: no proof stored")
	}
	cert, err := ident.DecodeCert(d.Proof.Cert)
	if err != nil {
		return err
	}
	sig, err := web.VerifyContent(cert, d.Proof.Target, d.Proof.Status, d.ContentType, d.Proof.Body, d.ContentSig)
	if err != nil {
		return err
	}
	if sig.Host.String() != d.ServerID {
		return errors.New("search: proof signed by another server")
	}
	u, err := web.ParseURL(d.URL)
	if err != nil || u.PathQ != d.Proof.Target {
		return errors.New("search: proof is for another path than the result's URL")
	}
	if u.Name == "" && u.ID != sig.Host {
		return errors.New("search: proof is from another server than the result's URL")
	}
	return nil
}

// maxIndexProof caps the proof bytes one index keeps; past it, new docs are
// stored without a proof (and so load as unsigned).
const maxIndexProof = 128 << 20

type Hit struct {
	Doc     Doc
	Score   float64
	Snippet string
	Terms   []string
}

type entry struct {
	doc    Doc
	length int
	terms  []string // distinct terms to remove when this URL is replaced
}

type Index struct {
	mu          sync.RWMutex
	saveMu      sync.Mutex
	docs        map[string]*entry
	postings    map[string]map[*entry]int
	totalLength int
	proofBytes  int
}

func NewIndex() *Index {
	return &Index{docs: make(map[string]*entry), postings: make(map[string]map[*entry]int)}
}

// scanWords reports complete words and their byte offsets in the original string.
func scanWords(s string, visit func(start int, word string) bool) {
	start, n := 0, 0
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if n == 0 {
				start = i
			}
			n++
			continue
		}
		if n > 0 && n <= 64 && !visit(start, s[start:i]) {
			return
		}
		n = 0
	}
	if n > 0 && n <= 64 {
		visit(start, s[start:])
	}
}

func Tokenize(s string) []string {
	var terms []string
	scanWords(s, func(_ int, word string) bool {
		terms = append(terms, strings.ToLower(word))
		return true
	})
	return terms
}

func (ix *Index) Add(d Doc) {
	d.Title, d.Text = stripControls(d.Title), stripControls(d.Text)
	e := &entry{doc: d}
	freq := make(map[string]int)
	add := func(s string, weight int) {
		scanWords(s, func(_ int, word string) bool {
			term := strings.ToLower(word)
			if freq[term] == 0 {
				e.terms = append(e.terms, term)
			}
			freq[term] += weight
			e.length++
			return true
		})
	}
	add(d.Title, 3)
	add(d.Text, 1)

	ix.mu.Lock()
	defer ix.mu.Unlock()
	if old := ix.docs[d.URL]; old != nil {
		ix.remove(old)
	}
	if d.Proof != nil {
		if ix.proofBytes+len(d.Proof.Body) > maxIndexProof {
			e.doc.Proof = nil
		} else {
			ix.proofBytes += len(d.Proof.Body)
		}
	}
	ix.docs[d.URL] = e
	ix.totalLength += e.length
	for term, tf := range freq {
		if ix.postings[term] == nil {
			ix.postings[term] = make(map[*entry]int)
		}
		ix.postings[term][e] = tf
	}
}

// stripControls drops C0/C1 control characters except newline and tab: page
// text must not drive the terminal or the agent reading the results.
func stripControls(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}

// Caller holds ix.mu for writing.
func (ix *Index) remove(e *entry) {
	for _, term := range e.terms {
		p := ix.postings[term]
		delete(p, e)
		if len(p) == 0 {
			delete(ix.postings, term)
		}
	}
	delete(ix.docs, e.doc.URL)
	ix.totalLength -= e.length
	if e.doc.Proof != nil {
		ix.proofBytes -= len(e.doc.Proof.Body)
	}
}

// RemoveServer drops every document fetched from server id (64 hex), under
// any site key (name or raw id).
func (ix *Index) RemoveServer(id string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, e := range ix.docs {
		if e.doc.ServerID == id {
			ix.remove(e)
		}
	}
}

// RemoveURL drops one document.
func (ix *Index) RemoveURL(u string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if e := ix.docs[u]; e != nil {
		ix.remove(e)
	}
}

// removeSiteExcept drops a site's documents that keep fails.
func (ix *Index) removeSiteExcept(site string, keep func(Doc) bool) int {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	n := 0
	for _, e := range ix.docs {
		if e.doc.Site == site && !keep(e.doc) {
			ix.remove(e)
			n++
		}
	}
	return n
}

func (ix *Index) RemoveSite(site string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for _, e := range ix.docs {
		if e.doc.Site == site {
			ix.remove(e)
		}
	}
}

func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.docs)
}

func (ix *Index) Docs() []Doc {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	docs := make([]Doc, 0, len(ix.docs))
	for _, e := range ix.docs {
		docs = append(docs, e.doc)
	}
	slices.SortFunc(docs, func(a, b Doc) int { return cmp.Compare(a.URL, b.URL) })
	return docs
}

func (ix *Index) Search(q string, limit int) []Hit {
	if limit <= 0 {
		return nil
	}
	var terms []string
	seen := make(map[string]bool)
	for _, term := range Tokenize(q) {
		if !seen[term] {
			seen[term] = true
			terms = append(terms, term)
		}
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if len(terms) == 0 || ix.totalLength == 0 {
		return nil
	}
	n := float64(len(ix.docs))
	avg := float64(ix.totalLength) / n
	type rank struct {
		entry   *entry
		matches int
		score   float64
	}
	ranks := make(map[*entry]rank)
	const k1, b = 1.2, 0.75
	for _, term := range terms {
		p := ix.postings[term]
		df := float64(len(p))
		idf := math.Log1p((n - df + 0.5) / (df + 0.5))
		for e, tf := range p {
			r := ranks[e]
			r.entry = e
			r.matches++
			r.score += idf * float64(tf) * (k1 + 1) / (float64(tf) + k1*(1-b+b*float64(e.length)/avg))
			ranks[e] = r
		}
	}
	ordered := make([]rank, 0, len(ranks))
	for _, r := range ranks {
		ordered = append(ordered, r)
	}
	slices.SortFunc(ordered, func(a, b rank) int {
		if c := cmp.Compare(b.matches, a.matches); c != 0 {
			return c
		}
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.entry.doc.URL, b.entry.doc.URL)
	})
	count := min(limit, len(ordered))
	hits := make([]Hit, 0, count)
	for _, r := range ordered[:count] {
		d := r.entry.doc
		hits = append(hits, Hit{Doc: d, Score: r.score, Snippet: snippet(d.Text, seen), Terms: slices.Clone(terms)})
	}
	return hits
}

func snippet(s string, terms map[string]bool) string {
	const width = 240
	if len(s) <= width || (len(s) <= utf8.UTFMax*width && utf8.RuneCountInString(s) <= width) {
		return s
	}
	// Choose the earliest passage containing the most distinct query terms.
	// Only matches inside one snippet-width window need to stay in memory.
	type match struct {
		term           string
		atByte, atRune int
	}
	var window []match
	counts := make(map[string]int)
	firstByte, padding, best := 0, 0, 0
	lastByte, lastRune := 0, 0
	scanWords(s, func(start int, word string) bool {
		term := strings.ToLower(word)
		if !terms[term] {
			return true
		}
		at := lastRune + utf8.RuneCountInString(s[lastByte:start])
		end := at + utf8.RuneCountInString(word)
		lastByte, lastRune = start+len(word), end
		for len(window) > 0 && end-window[0].atRune > width-2 {
			old := window[0].term
			window = window[1:]
			counts[old]--
			if counts[old] == 0 {
				delete(counts, old)
			}
		}
		window = append(window, match{term, start, at})
		counts[term]++
		if len(counts) > best {
			best = len(counts)
			padding = min(width/4, width-2-(end-window[0].atRune))
			firstByte = window[0].atByte
		}
		return best < len(terms)
	})
	start := firstByte
	for i := 0; i < padding && start > 0; i++ {
		_, n := utf8.DecodeLastRuneInString(s[:start])
		start -= n
	}
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	end := start
	for i := utf8.RuneCountInString(prefix); i < width && end < len(s); i++ {
		_, n := utf8.DecodeRuneInString(s[end:])
		end += n
	}
	if end == len(s) {
		return prefix + s[start:end]
	}
	_, n := utf8.DecodeLastRuneInString(s[:end])
	return prefix + s[start:end-n] + "…"
}
