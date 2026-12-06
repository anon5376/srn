package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"srn/internal/agent"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/search"
	"srn/internal/web"
)

// searchCmd runs `srn search`: crawl srn:// sites into an index, serve the
// search site over SRN, or query the index locally.
func searchCmd(args []string) {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, `usage:
  srn search -crawl -seed host:port -seed-id hex -data DIR [-names a,b.c] [-url srn://...] [-chain-names=true] [-dht=true]
             [-max-pages 50] [-max-sites 200] [-allow-private]
      discover sites (names on chain, role:web DHT cards, -names, -url, links between sites), fetch them over SRN
      (Markdown preferred), check each page's Srn-Content-Sig, and save the index in DIR
  srn search -serve -data DIR -name search [-keys keys] [-listen 127.0.0.1:0] [-seed host:port -seed-id hex] [-reload 1m]
      serve the search site over SRN (GET /?q=, /?q=&format=md, /search.json?q=); without -seed it does not join the DHT
  srn search -q "words" -data DIR [-json]
      query the index locally`)
		fs.PrintDefaults()
	}
	crawl := fs.Bool("crawl", false, "crawl sites into the index")
	serve := fs.Bool("serve", false, "serve the search site over SRN")
	query := fs.String("q", "", "query the index locally")
	asJSON := fs.Bool("json", false, "-q: print JSON")
	data := fs.String("data", "search-data", "index directory")
	seedAddr := fs.String("seed", "", "DHT seed host:port (also the chain node, unless -chain)")
	seedID := fs.String("seed-id", "", "seed root id (hex)")
	chainAddr := fs.String("chain", "", "full node for names and chain discovery host:port (default: the seed)")
	chainID := fs.String("chain-id", "", "that full node's root id (hex)")
	extraNames := fs.String("names", "", "crawl: extra SRN names to crawl (subnames such as blog.post are not listed on chain)")
	extraURLs := fs.String("url", "", "crawl: extra site URLs, comma-separated (srn://<id>@host:port/ or srn://name/)")
	useChain := fs.Bool("chain-names", true, "crawl: discover names from name transactions on chain")
	useDHT := fs.Bool("dht", true, "crawl: discover servers from role:web DHT cards")
	maxPages := fs.Int("max-pages", 50, "crawl: pages per site (a site's agent.json max_pages can lower it)")
	maxSites := fs.Int("max-sites", 200, "crawl: sites per crawl")
	allowPrivate := fs.Bool("allow-private", false, "crawl: allow loopback/private endpoints (local testnets only)")
	maxBytes := fs.Int64("max-bytes", 256<<20, "crawl: response bytes read per crawl")
	maxTime := fs.Duration("max-time", 30*time.Minute, "crawl: wall time per crawl")
	name := fs.String("name", "search", "serve: node name (its keys are derived from -keys)")
	fs.StringVar(&agent.KeysDir, "keys", "keys", "serve: key directory")
	listen := fs.String("listen", "127.0.0.1:0", "serve: listen address")
	advertise := fs.String("advertise", "", "serve: public host:port for the DHT card")
	reload := fs.Duration("reload", time.Minute, "serve: reload the index from -data this often (0 = never)")
	logPath := fs.String("log", "search.log", "serve: event log")
	spv := spvFlags(fs)
	fs.Parse(args)
	switch {
	case *query != "":
		ix, err := search.Load(*data)
		if err != nil {
			fail(err)
		}
		hits := ix.Search(*query, 20)
		if *asJSON {
			b, _ := json.MarshalIndent(hits, "", "  ")
			fmt.Println(string(b))
			return
		}
		fmt.Printf("%d results for %q (%d pages indexed)\n\n", len(hits), *query, ix.Len())
		for i, h := range hits {
			sig := "signed"
			if !h.Doc.Signed {
				sig = "unsigned"
			}
			fmt.Printf("%d. %s\n   %s\n   %s\n   server %s (%s) score %.3f\n\n", i+1, termSafe(h.Doc.Title), termSafe(h.Doc.URL), termSafe(h.Snippet), h.Doc.ServerID, sig, h.Score)
		}
	case *crawl:
		cn, err := spv.connect(*seedAddr, *seedID, *chainAddr, *chainID)
		if err != nil {
			fail(err)
		}
		if !*allowPrivate { // sites choose the endpoints we dial: keep them off this machine and its LAN
			mine := map[string]bool{*seedAddr: true, *chainAddr: true} // the operator's own nodes are trusted as given
			for _, a := range []string{*seedAddr, *chainAddr} {
				if ta, err := net.ResolveTCPAddr("tcp", a); err == nil && a != "" {
					mine[ta.String()] = true // as their own cards may write them
				}
			}
			filter := func(ep string) (string, error) {
				if mine[ep] && ep != "" {
					return ep, nil
				}
				return web.PublicEndpoint(ep)
			}
			cn.EndpointFilter = filter
			if cn.DHT != nil {
				cn.DHT.EndpointFilter = filter
			}
		}
		seeds := discoverSites(cn, *seedAddr, *seedID, *chainAddr, *chainID, *useChain, *useDHT, split(*extraNames), split(*extraURLs), *maxSites)
		fmt.Printf("crawling %d seed sites\n", len(seeds))
		ix, err := search.Load(*data)
		if err != nil {
			fail(err)
		}
		c := &search.Crawler{Fetch: srnFetcher(cn, !*allowPrivate), MaxPagesPerSite: *maxPages, MaxSites: *maxSites, MaxBytes: *maxBytes, MaxDuration: *maxTime,
			Log: func(ev string, m map[string]any) {
				b, _ := json.Marshal(m)
				fmt.Fprintf(os.Stderr, "%s %s %s\n", time.Now().Format("15:04:05"), ev, b)
			}}
		c.Checkpoint = func() {
			if err := ix.Save(*data); err != nil {
				fmt.Fprintf(os.Stderr, "checkpoint: %v\n", err)
			}
		}
		reps := c.Crawl(seeds, ix)
		if err := ix.Save(*data); err != nil {
			fail(err)
		}
		for _, r := range reps {
			status := fmt.Sprintf("%d pages (%d signed, %d unsigned, %d rejected)", r.Pages, r.Signed, r.Unsigned, r.Rejected)
			if r.OptedOut {
				status = "opted out (agent.json index:false)"
			}
			if r.Error != "" {
				status += " error: " + r.Error
			}
			fmt.Printf("  %-24s %s  %s\n", r.Site, short(r.ServerID), status)
		}
		fmt.Printf("index: %d pages in %s\n", ix.Len(), filepath.Join(*data, "docs.json"))
	case *serve:
		ix, err := search.Load(*data)
		if err != nil {
			fail(err)
		}
		site := search.NewSite(ix)
		site.SetIndex(ix, modTime(*data))
		c := agent.Config{Role: "web", Name: *name, Listen: *listen, Advertise: *advertise, LogPath: *logPath,
			SeedEndpoint: *seedAddr, SeedID: *seedID, WebApp: site.Handle}
		n, err := agent.Start(c)
		if err != nil {
			fail(err)
		}
		if err := n.JoinNetwork(); err != nil {
			fail(err)
		}
		var stop atomic.Bool
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		go func() { <-sig; stop.Store(true) }()
		if *reload > 0 {
			go func() {
				last := modTime(*data)
				for !stop.Load() {
					time.Sleep(*reload)
					if t := modTime(*data); t.After(last) {
						if ix, err := search.Load(*data); err == nil {
							site.SetIndex(ix, t)
							last = t
							fmt.Printf("%s index reloaded: %d pages\n", time.Now().Format("15:04:05"), ix.Len())
						}
					}
				}
			}()
		}
		fmt.Printf("search site: %d pages indexed\n", ix.Len())
		err = agent.RunWeb(n, &stop)
		n.Log.Close()
		if err != nil {
			fail(err)
		}
	default:
		fs.Usage()
		os.Exit(2)
	}
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func short(hexID string) string {
	if id, err := ident.ParseID(hexID); err == nil {
		return web.HostID(id)[:16] + "…"
	}
	return "-"
}

func modTime(dir string) time.Time {
	st, err := os.Stat(filepath.Join(dir, "docs.json"))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// discoverSites lists crawl seeds: -url and -names first, then names found in
// name transactions on chain (resolved, so names without a live record are
// left out), then role:web DHT cards of servers no name already covers.
func discoverSites(cn *agent.Net, seedAddr, seedID, chainAddr, chainID string, useChain, useDHT bool, extraNames, extraURLs []string, maxSites int) []search.Seed {
	var seeds []search.Seed
	if maxSites <= 0 {
		maxSites = 200 // the crawler's default
	}
	seen := map[string]bool{}
	covered := map[ident.ID]bool{}
	add := func(u, src string) {
		if !seen[u] && len(seeds) < maxSites {
			seen[u] = true
			seeds = append(seeds, search.Seed{URL: u, Source: src})
		}
	}
	for _, u := range extraURLs {
		if pu, err := web.ParseURL(u); err == nil {
			add(pu.String(), "flag")              // this exact page first, then the site from /
			if pu.Name != "" && cn.Names != nil { // its server is covered: skip its DHT card
				if res, err := cn.Names.Resolve(pu.Name); err == nil {
					covered[res.ServerID] = true
				}
			} else {
				covered[pu.ID] = true
			}
		} else {
			fmt.Fprintf(os.Stderr, "skipping -url %s: %v\n", u, err)
		}
	}
	resolve := func(n, src string) {
		if names.Valid(n) != nil || len(seeds) >= maxSites || seen["srn://"+n+"/"] {
			return
		}
		if cn.Names != nil {
			res, err := cn.Names.Resolve(n)
			if err != nil {
				fmt.Fprintf(os.Stderr, "name %s: %v\n", n, err)
				if src != "flag" || !errors.Is(err, names.ErrNotFound) || errors.Is(err, names.ErrNoRecord) {
					return
				}
				// A named -names entry that lapsed is still crawled: the
				// crawler then removes what it served.
			} else if err := search.WebName(res); err != nil {
				fmt.Fprintf(os.Stderr, "name %s: %v\n", n, err) // tier rule: not a site
				return
			} else {
				covered[res.ServerID] = true
			}
		}
		add("srn://"+n+"/", src)
	}
	for _, n := range extraNames {
		resolve(n, "flag")
	}
	if useChain {
		addr, idHex := chainAddr, chainID
		if addr == "" {
			addr, idHex = seedAddr, seedID
		}
		if id, err := ident.ParseID(idHex); err == nil && addr != "" {
			ns, err := agent.ChainNames(cn.Sess, addr, id, 0)
			if err != nil {
				fmt.Fprintf(os.Stderr, "chain discovery: %v\n", err)
			}
			fmt.Printf("chain: %d names in name transactions\n", len(ns))
			for _, n := range ns {
				resolve(n, "chain")
			}
		}
	}
	if useDHT && cn.DHT != nil {
		cards := cn.DHT.FindCap("role:web")
		fmt.Printf("dht: %d role:web cards\n", len(cards))
		for _, c := range cards {
			cert, err := ident.DecodeCert(c.Cert)
			if err != nil || covered[cert.ID()] || c.Endpoint == "" {
				continue
			}
			covered[cert.ID()] = true
			add("srn://"+web.HostID(cert.ID())+"@"+c.Endpoint+"/", "dht")
		}
	}
	return seeds
}

// srnFetcher fetches over SRN for the crawler. Name resolutions are cached
// for a minute (each page of a site would otherwise ask the chain again). A
// tiered name whose record does not list web.open fails before any dial
// (search.WebName), whether it came from discovery, a link or -url.
func srnFetcher(cn *agent.Net, publicOnly bool) search.Fetcher {
	var resolveName web.NameResolver
	if cn.Names != nil {
		resolveName = crawlNameResolver(cn.Names.Resolve)
	}
	return func(raw, accept string) (*search.FetchResult, error) {
		u, err := web.ParseURL(raw)
		if err != nil {
			return nil, err
		}
		r, err := web.FetchWith(cn.Sess, u, cn.ResolveID, resolveName, web.FetchOptions{Accept: accept, PublicOnly: publicOnly, MaxBody: 4 << 20, Timeout: time.Minute})
		if err != nil {
			return nil, crawlErr(err)
		}
		return &search.FetchResult{URL: raw, Code: r.Code, ContentType: r.Header.Get("Content-Type"), Body: r.Body, ServerID: r.PeerID, VerifiedName: r.VerifiedName,
			Cert: r.PeerCert, ContentSig: r.Header.Get(web.HdrContentSig), Target: r.Target, NoIndex: robotsNoIndex(r.Header.Values("X-Robots-Tag"))}, nil
	}
}

// crawlNameResolver wraps resolve for the crawler: results are cached for a
// minute, and a tiered name that fails search.WebName is an error, so the
// fetch never dials it.
func crawlNameResolver(resolve func(string) (*names.Resolution, error)) web.NameResolver {
	type entry struct {
		res *names.Resolution
		err error
		at  time.Time
	}
	var mu sync.Mutex
	cache := map[string]entry{}
	return func(n string) (*names.Resolution, error) {
		mu.Lock()
		e, ok := cache[n]
		mu.Unlock()
		if ok && time.Since(e.at) < time.Minute && (e.err != nil || e.res.Fresh(time.Now()) == nil) {
			return e.res, e.err
		}
		res, err := resolve(n)
		if err == nil {
			err = search.WebName(res) // never dial a tiered name that does not serve pages
		}
		if err != nil {
			res = nil
		}
		mu.Lock()
		cache[n] = entry{res, err, time.Now()}
		mu.Unlock()
		return res, err
	}
}

// robotsNoIndex reads X-Robots-Tag values ("noindex", "none", "noindex, nofollow").
func robotsNoIndex(vs []string) bool {
	for _, v := range vs {
		for _, d := range strings.Split(strings.ToLower(v), ",") {
			if d = strings.TrimSpace(d); d == "noindex" || d == "none" {
				return true
			}
		}
	}
	return false
}

// termSafe replaces control characters a page could use to drive the terminal.
func termSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
}

// crawlErr marks a name that is not active on chain as gone, so the crawler
// drops its results. An empty DHT lookup (names.ErrNoRecord) may be
// momentary and is an ordinary failure.
func crawlErr(err error) error {
	if errors.Is(err, names.ErrNotFound) && !errors.Is(err, names.ErrNoRecord) {
		return fmt.Errorf("%w: %v", search.ErrGone, err)
	}
	return err
}
