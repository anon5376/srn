package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"slices"
	"strings"
	"time"

	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/web"
)

type FetchResult struct {
	URL         string
	Code        int
	ContentType string
	Body        []byte
	ServerID    ident.ID
	Cert        *ident.SessionCert
	ContentSig  string
	Target      string
	NoIndex     bool // X-Robots-Tag says noindex or none (the server keeps an HTML page's robots meta when it converts it)
	// VerifiedName is the name the fetch reached when its record verified
	// and the handshake authenticated exactly the server it names
	// (web.Response.VerifiedName); "" for raw-id URLs.
	VerifiedName string
}

type Fetcher func(rawURL, accept string) (*FetchResult, error)

type Seed struct {
	URL    string
	Source string
}

type Crawler struct {
	Fetch           Fetcher
	MaxPagesPerSite int
	MaxSites        int
	Log             func(event string, fields map[string]any)
	Now             func() time.Time
	// MaxBytes caps the response bytes one crawl reads (default 256 MiB);
	// MaxDuration caps its wall time (default 30 min). Both stop new fetches.
	MaxBytes    int64
	MaxDuration time.Duration
	// Checkpoint, if set, runs after every 20 indexed pages, at most once a
	// minute (the CLI saves the index, so a killed crawl keeps its work).
	Checkpoint func()
}

const (
	maxDocText = 256 << 10 // text kept per document (ranking and snippets)
	maxProof   = 4 << 20   // response bytes kept as a proof per signed document (a larger one loses "signed" on reload)
)

type SiteReport struct {
	Site, ServerID, Error             string
	Pages, Signed, Unsigned, Rejected int
	OptedOut                          bool
}

const manifestPath = "/" + web.SiteManifestFile
const acceptPage = "text/markdown, text/html;q=0.9, text/plain;q=0.8"

type crawlSite struct {
	base                 web.URL
	report               SiteReport
	id                   ident.ID
	initialized, stopped bool
	limit, attempts      int
	seen                 map[string]bool
	failures             int // consecutive failed page fetches
}

// maxSiteFailures stops a site after this many failed fetches in a row, so
// links to unreachable servers cannot hold the crawl for hours.
const maxSiteFailures = 3

type crawlPage struct {
	site   *crawlSite
	target string
}

type crawlRun struct {
	*Crawler
	ix                 *Index
	sites              map[string]*crawlSite
	order              []*crawlSite
	queue              []crawlPage
	maxSites, maxPages int
	optedOut           map[ident.ID]bool // servers whose agent.json says index:false, under any site key
	bytes              int64
	deadline           time.Time
	indexed            int
	spent              bool // byte or time budget used up
	lastCheckpoint     time.Time
}

var errBudget = errors.New("search: crawl byte or time budget spent")

// ErrNotWebName is what WebName returns for a tiered name whose record does
// not say it serves pages.
var ErrNotWebName = errors.New("search: name does not serve pages under its tier rule")

// WebName applies the name-tier rules (spec §5c.0) to a crawl: a legacy name
// (no tier) is crawled as before; a tiered name only when its verified
// record lists web.open, which every .site record must and an .agent, .box
// or .svc record may. So mailboxes, paid services and agents that do not
// claim to serve pages are never fetched. .self hosts never get here:
// names.Valid and web.ParseURL refuse them before any lookup.
func WebName(res *names.Resolution) error {
	if res == nil || res.Record == nil {
		return errors.New("search: no verified name record")
	}
	tier := names.Tier(res.Name)
	if tier == "" || slices.Contains(res.Record.Capabilities, "web.open") {
		return nil
	}
	return fmt.Errorf("%w: %s is a .%s name and its record does not list web.open", ErrNotWebName, res.Name, tier)
}

// ErrGone is what a Fetcher wraps when the site definitively has no server
// now (its name has no live record): the site's results are removed.
var ErrGone = errors.New("search: site gone")

func (c *Crawler) Crawl(seeds []Seed, ix *Index) []SiteReport {
	run := crawlRun{Crawler: c, ix: ix, sites: make(map[string]*crawlSite), maxSites: c.MaxSites, maxPages: c.MaxPagesPerSite, optedOut: map[ident.ID]bool{}}
	if c.MaxBytes <= 0 {
		run.Crawler = &Crawler{}
		*run.Crawler = *c
		run.MaxBytes = 256 << 20
	}
	d := c.MaxDuration
	if d <= 0 {
		d = 30 * time.Minute
	}
	run.deadline = time.Now().Add(d)
	if run.maxSites <= 0 {
		run.maxSites = 200
	}
	if run.maxPages <= 0 {
		run.maxPages = 50
	}
	for _, seed := range seeds {
		if u, err := web.ParseURL(seed.URL); err == nil {
			run.discover(u, seed.Source)
		}
	}
	for i := 0; i < len(run.queue); i++ {
		page := run.queue[i]
		s := page.site
		if !s.initialized {
			s.initialized = true
			run.manifest(s)
		}
		if s.stopped || s.attempts >= s.limit {
			continue
		}
		if run.spent || run.bytes >= run.MaxBytes || time.Now().After(run.deadline) {
			run.event("crawl_budget_spent", "", errBudget)
			break
		}
		s.attempts++
		run.page(s, page.target)
	}
	reports := make([]SiteReport, 0, len(run.order))
	for _, s := range run.order {
		reports = append(reports, s.report)
	}
	return reports
}

func siteKey(u *web.URL) string {
	if u.Name != "" {
		return u.Name
	}
	return web.HostID(u.ID)
}

func (r *crawlRun) discover(u *web.URL, source string) {
	key := siteKey(u)
	s := r.sites[key]
	if s == nil {
		if len(r.sites) >= r.maxSites {
			return
		}
		base := *u
		base.PathQ = "/"
		// A hyperlink may name an identity but cannot choose a dial endpoint.
		if source == "link" {
			base.Hint = ""
		}
		s = &crawlSite{base: base, report: SiteReport{Site: key}, limit: r.maxPages, seen: map[string]bool{manifestPath: true}}
		r.sites[key] = s
		r.order = append(r.order, s)
		if source == "link" { // a link's page may be dead: the home page first
			r.enqueue(s, "/")
			r.enqueue(s, u.PathQ)
			return
		}
		r.enqueue(s, u.PathQ) // an explicit page first, so a small budget still reaches it
		r.enqueue(s, "/")
		return
	}
	r.enqueue(s, u.PathQ)
}

func (r *crawlRun) enqueue(s *crawlSite, target string) {
	if s.stopped || !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.Contains(target, `\`) {
		return
	}
	target, _, _ = strings.Cut(target, "#")
	// The manifest has its own request and does not spend the page budget.
	if s.seen[target] || len(s.seen)-1 >= s.limit {
		return
	}
	s.seen[target] = true
	r.queue = append(r.queue, crawlPage{s, target})
}

// transportError is a fetch that did not get an answer.
type transportError struct{ err error }

func (e transportError) Error() string { return e.err.Error() }
func (e transportError) Unwrap() error { return e.err }

func (r *crawlRun) event(name, rawURL string, err error) {
	if r.Log != nil && rawURL == "" {
		r.Log(name, map[string]any{"error": err.Error()})
		return
	}
	if r.Log != nil {
		r.Log(name, map[string]any{"url": rawURL, "error": err.Error()})
	}
}

// fetch binds each response to the requested URL, actual target, and the site's
// first authenticated peer, including when the manifest was served by an old peer.
func (r *crawlRun) fetch(s *crawlSite, target, accept string) (*FetchResult, error) {
	u := s.base
	u.PathQ = target
	raw := u.String()
	if r.Fetch == nil {
		return nil, errors.New("search: missing fetcher")
	}
	if r.spent || r.bytes >= r.MaxBytes || time.Now().After(r.deadline) {
		r.spent = true // checked before every request, manifests included
		return nil, errBudget
	}
	res, err := r.Fetch(raw, accept)
	if err == nil && res == nil {
		err = errors.New("search: empty fetch result")
	}
	if err != nil {
		r.event("crawl_fetch_error", raw, err)
		return nil, transportError{err}
	}
	r.bytes += int64(len(res.Body))
	switch {
	case res.ServerID == (ident.ID{}):
		err = errors.New("search: missing authenticated server identity")
	case (s.base.Name == "" && res.ServerID != s.base.ID) || (s.report.ServerID != "" && res.ServerID != s.id):
		err = errors.New("search: authenticated server identity changed")
		s.stopped = true
		s.report.Error = err.Error()
	case res.URL != raw || res.Target != target:
		err = errors.New("search: fetched URL or target differs from request")
	case s.base.Name != "" && res.VerifiedName != s.base.Name:
		// A name result must stay bound to a verified, live record naming
		// the server that answered.
		err = errors.New("search: name binding not verified for this fetch")
	default:
		if s.report.ServerID == "" {
			// First answer for this site: results it kept from an earlier
			// crawl under another server (the name changed hands) go,
			// before anything else can stop the site.
			id := res.ServerID.String()
			r.ix.removeSiteExcept(s.report.Site, func(d Doc) bool { return d.ServerID == id })
		}
		if r.optedOut[res.ServerID] {
			err = errors.New("search: server opted out of indexing")
			s.stopped, s.report.OptedOut = true, true
			s.report.ServerID = res.ServerID.String()
			break
		}
		s.id = res.ServerID
		s.report.ServerID = s.id.String()
		if res.ContentSig != "" {
			var sig *web.ContentSig
			sig, err = web.VerifyContent(res.Cert, target, res.Code, res.ContentType, res.Body, res.ContentSig)
			if err == nil && sig.Host != s.id {
				err = errors.New("search: signer differs from authenticated peer")
			}
		}
	}
	if err != nil {
		s.report.Rejected++
		r.event("crawl_rejected", raw, err)
		return nil, err
	}
	return res, nil
}

func (r *crawlRun) manifest(s *crawlSite) {
	res, err := r.fetch(s, manifestPath, "application/json")
	if err != nil {
		if errors.Is(err, ErrGone) { // a lapsed name: nothing it served stays findable
			r.ix.RemoveSite(s.report.Site)
		}
		// Fail closed: an opt-out that could not be read is not ignored,
		// and an unreachable site costs one fetch, not a page budget.
		s.stopped = true
		if s.report.Error == "" {
			s.report.Error = "agent.json: " + err.Error()
		}
		return
	}
	if res.Code >= 500 { // the site is failing now: try it next crawl, never past an unread opt-out
		s.stopped = true
		s.report.Error = fmt.Sprintf("agent.json: status %d", res.Code)
		return
	}
	if res.Code != 200 { // no manifest (older servers): crawl from links
		return
	}
	var m web.Manifest
	if json.Unmarshal(res.Body, &m) != nil {
		// A JSON answer that does not parse may be an opt-out written
		// badly: fail closed. Anything else (an app that answers every path
		// with its HTML page) means no manifest.
		if mt, _, _ := mime.ParseMediaType(res.ContentType); mt == "application/json" || strings.HasSuffix(mt, "+json") {
			s.stopped = true
			s.report.Error = "agent.json: malformed"
		}
		return
	}
	if m.Index != nil && !*m.Index {
		s.report.OptedOut = true
		s.stopped = true
		r.optedOut[s.id] = true
		r.ix.RemoveSite(s.report.Site)
		r.ix.RemoveServer(s.id.String()) // every alias of this server
		return
	}
	if m.MaxPages > 0 {
		s.limit = min(s.limit, m.MaxPages)
	}
	for _, p := range m.Pages {
		// Never resolve a manifest path as a URL: authority and identity are
		// exclusively the site's. ParseURL also rejects whitespace and controls.
		if !strings.HasPrefix(p.Path, "/") {
			continue
		}
		if u, err := web.ParseURL(strings.TrimSuffix(s.base.String(), "/") + p.Path); err == nil {
			r.enqueue(s, u.PathQ)
		}
	}
}

func (r *crawlRun) page(s *crawlSite, target string) {
	res, err := r.fetch(s, target, acceptPage)
	if err != nil {
		if target == "/" {
			s.report.Error = err.Error()
		}
		switch {
		case errors.Is(err, web.ErrBodyTooLarge): // the site answered: not a failure, and the streak ends
			s.failures = 0
		case errors.As(err, new(transportError)): // unreachable, not a page that failed checks
			if s.failures++; s.failures >= maxSiteFailures {
				s.stopped = true
			}
		}
		return
	}
	s.failures = 0
	u := s.base
	u.PathQ = target
	raw := u.String()
	if res.Code == 404 || res.Code == 410 { // gone: a transient failure keeps the old copy, a definitive one does not
		r.ix.RemoveURL(raw)
		return
	}
	if res.Code != 200 {
		return
	}
	p, converted := pageOf(res.ContentType, res.Body, raw)
	if p == nil {
		return
	}
	if p.NoIndex || res.NoIndex {
		r.ix.mu.Lock()
		if e := r.ix.docs[raw]; e != nil {
			r.ix.remove(e)
		}
		r.ix.mu.Unlock()
	} else {
		now := r.Now
		if now == nil {
			now = time.Now
		}
		signed := res.ContentSig != ""
		d := Doc{URL: raw, Site: s.report.Site, ServerID: s.id.String(), Title: p.Title, Text: p.Text,
			ContentType: res.ContentType, ContentSig: res.ContentSig, Signed: signed, Converted: converted, Fetched: now().UTC()}
		if signed && res.Cert != nil && len(res.Body) <= maxProof {
			d.Proof = &Proof{Target: target, Status: res.Code, Body: res.Body, Cert: res.Cert.Encode()}
		}
		r.ix.Add(d)
		if r.indexed++; r.Checkpoint != nil && r.indexed%20 == 0 && time.Since(r.lastCheckpoint) >= time.Minute {
			r.lastCheckpoint = time.Now()
			r.Checkpoint()
		}
		s.report.Pages++
		if signed {
			s.report.Signed++
		} else {
			s.report.Unsigned++
		}
	}
	for _, link := range p.Links {
		u, err := web.ParseURL(link)
		if err != nil {
			continue
		}
		if siteKey(u) == s.report.Site || (u.Name == "" && u.ID == s.id) {
			r.enqueue(s, u.PathQ)
		} else {
			r.discover(u, "link")
		}
	}
}

// pageOf reads a served body the way the index stores it: Markdown as
// served, HTML converted here, plain text as is; nil for other types. The
// text is capped at maxDocText. Load uses it to rebuild a signed doc's title
// and text from its proof, so what a result shows is what was signed.
func pageOf(ctype string, body []byte, rawURL string) (*web.Page, string) {
	media, _, err := mime.ParseMediaType(ctype)
	if err != nil {
		return nil, ""
	}
	var p *web.Page
	var converted string
	switch media {
	case "text/markdown":
		p, converted = web.ParseMarkdown(string(body), rawURL), "server-md"
	case "text/html":
		p, converted = web.ConvertHTML(body, rawURL), "client-md"
	case "text/plain":
		p, converted = &web.Page{Text: string(body)}, "server-text"
	default:
		return nil, ""
	}
	if len(p.Text) > maxDocText {
		p.Text = strings.ToValidUTF8(p.Text[:maxDocText], "")
	}
	return p, converted
}
