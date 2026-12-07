// Package gateway is `srn gateway`: an HTTP/1.1 JSON API in front of
// one SRN chain node, for web wallets that cannot speak SRN/0.1 themselves.
//
// The gateway reaches the chain over SRN/0.1, pinned to the node's root id, so
// what it serves is that node's view of the chain (not a proof). It speaks
// plain HTTP and never links crypto/tls: it listens on loopback, and public
// hosting needs a TLS-terminating front (Cloudflare Tunnel, a reverse proxy)
// that the operator chooses. See prototype/wallet/DEPLOY.md.
//
// Requests are parsed with the bridge's strict HTTP/1.1 rules
// (web.ReadRequestHead); only POST /v1/submit accepts a body,
// every connection carries one request, responses are capped in size, CORS is
// limited to configured origins, and each client IP has a token bucket.
package gateway

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"

	"srn/internal/chain"
	"srn/internal/names"
	"srn/internal/node"
	"srn/internal/web"
)

// The coin has no name yet. OWNER TO CHOOSE: change these two, and the same
// pair in prototype/wallet/site/wallet/wallet.js (const WALLET.coin), before launch.
const (
	CoinName   = "Lattice"
	CoinTicker = "LTX"
)

// AtomsPerCoin is the chain's base units per coin (chain.Coin, spec/economics.md).
const AtomsPerCoin = chain.Coin

// Decimals is the number of fractional digits AtomsPerCoin implies.
var Decimals = func() int {
	d, c := 0, uint64(AtomsPerCoin)
	for c > 1 {
		if c%10 != 0 {
			panic("gateway: chain.Coin is not a power of ten")
		}
		c /= 10
		d++
	}
	return d
}()

// FormatAtoms renders atoms as an exact decimal coin amount ("12.00000500").
func FormatAtoms(a uint64) string {
	return fmt.Sprintf("%d.%0*d", a/AtomsPerCoin, Decimals, a%AtomsPerCoin)
}

const (
	MaxHead     = 8 << 10  // request line plus headers
	MaxResponse = 32 << 10 // encoded JSON body
	ioTimeout   = 15 * time.Second
)

// Tip is the chain tip as the backend sees it.
type Tip struct {
	ChainID   string
	Height    uint64
	Hash      chain.Hash
	Time      int64 // header time, unix ms
	SpacingMs int64 // mean block spacing over recent headers (0 = unknown)
	Supply    uint64
	BaseFee   uint64
	HasSupply bool // Supply and BaseFee were read at this same tip
}

// Backend answers the gateway's chain queries.
type Backend interface {
	Tip() (Tip, error)
	Account(chain.Address) (node.AccountView, error)
	Name(top string) (*chain.NameView, error)       // on-chain state of a top-level name
	Resolve(name string) (*names.Resolution, error) // verified name record (names.ErrNotFound if none)
	Tx(chain.Hash) (node.TxStatus, error)
	Recent(n int) ([]chain.Header, []chain.Hash, error) // newest last, at most n
}

// RecentBlocks is how many recent block headers /v1/blocks lists.
const RecentBlocks = 20

// Config configures a Server.
type Config struct {
	Backend      Backend
	Submit       func(*chain.Tx) (chain.Hash, error) // optionally use a dedicated pinned session
	AllowOrigins []string                            // exact origins ("https://wallet.example.pages.dev"); "*" allows any
	RatePerMin   int                                 // sustained requests per client IP per minute (default 120)
	Burst        int                                 // bucket size (default 30)
	// ClientIPHeader, if set (e.g. "CF-Connecting-IP"), names a header that
	// carries the real client address. It is honored only on connections from
	// loopback, where a local TLS front (cloudflared, a reverse proxy) runs.
	ClientIPHeader string
	MaxConns       int    // concurrent connections (default 256)
	Node, NodeID   string // upstream, shown in /v1/tip
	Log            func(ev string, m map[string]any)
	Now            func() time.Time
}

type Server struct {
	cfg         Config
	sem         chan struct{}
	lim         limiter
	submitLimit limiter
	submitSlots chan struct{}
	cache       respCache
}

func New(cfg Config) *Server {
	if cfg.RatePerMin <= 0 {
		cfg.RatePerMin = 120
	}
	if cfg.Burst <= 0 {
		cfg.Burst = 30
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 256
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Server{cfg: cfg, sem: make(chan struct{}, cfg.MaxConns)}
	s.lim = limiter{rate: float64(cfg.RatePerMin) / 60, burst: float64(cfg.Burst), b: map[string]*bucket{}}
	s.submitLimit = limiter{rate: 1, burst: 12, b: map[string]*bucket{}}
	s.submitSlots = make(chan struct{}, 2)
	if s.cfg.Submit == nil {
		if upstream, ok := cfg.Backend.(interface {
			Submit(*chain.Tx) (chain.Hash, error)
		}); ok {
			s.cfg.Submit = upstream.Submit
		}
	}
	s.cache = respCache{m: map[string]cacheEntry{}}
	return s
}

func (s *Server) log(ev string, m map[string]any) {
	if s.cfg.Log != nil {
		s.cfg.Log(ev, m)
	}
}

// Serve accepts connections until ln fails.
func (s *Server) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		select {
		case s.sem <- struct{}{}:
			go func() { defer func() { <-s.sem }(); s.Handle(c) }()
		default:
			c.SetWriteDeadline(time.Now().Add(time.Second))
			writeJSON(c, 503, nil, map[string]any{"error": "gateway busy"})
			c.Close()
		}
	}
}

// Handle serves one request on c and closes it.
func (s *Server) Handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(ioTimeout))
	method, target, h, reader, err := web.ReadRequestHeadWithBody(c, MaxHead)
	if err != nil {
		switch {
		case errors.Is(err, web.ErrHeadTooLarge):
			writeJSON(c, 431, nil, map[string]any{"error": "request head too large"})
		case errors.Is(err, web.ErrMalformed), errors.Is(err, io.ErrUnexpectedEOF):
			writeJSON(c, 400, nil, map[string]any{"error": "bad request"})
		}
		return // EOF before a request, timeouts: nothing to answer
	}
	if len(h.Values("Origin")) > 1 { // ambiguous: which origin would CORS be for? (A9-M8)
		writeJSON(c, 400, nil, map[string]any{"error": "more than one Origin header"})
		return
	}
	ip, err := s.clientIP(c, h)
	if err != nil {
		writeJSON(c, 400, nil, map[string]any{"error": "bad client address header"})
		return
	}
	extra := map[string]string{}
	o := h.Get("Origin")
	originOK := o == "" || s.originAllowed(o)
	if o != "" && originOK {
		extra["Access-Control-Allow-Origin"] = o
		extra["Vary"] = "Origin"
	}
	// The rate limit comes first, so refused origins cannot flood (A9-L3).
	if !s.lim.allow(rateKey(ip), s.cfg.Now()) { // with CORS headers, so the wallet can read why
		extra["Retry-After"] = "10"
		writeJSON(c, 429, extra, map[string]any{"error": "rate limit"})
		return
	}
	if !originOK {
		writeJSON(c, 403, nil, map[string]any{"error": "origin not allowed"})
		return
	}
	// Framing is checked for every method, preflights included (A9-L3).
	n, code, err := web.RequestBodyLen(h)
	if err != nil {
		writeJSON(c, code, extra, map[string]any{"error": "bad request framing"})
		return
	}
	path, _, _ := strings.Cut(target, "?")
	allow := "GET, OPTIONS"
	if path == "/v1/submit" {
		allow = "POST, OPTIONS"
		if method == "POST" {
			s.submit(c, extra, h, reader, n)
			return
		}
	}
	if method != "OPTIONS" && (method != "GET" || path == "/v1/submit") {
		extra["Allow"] = allow
		writeJSON(c, 405, extra, map[string]any{"error": "method not allowed"})
		return
	}
	if n > 0 {
		writeJSON(c, 413, extra, map[string]any{"error": "request bodies are not accepted"})
		return
	}
	if method == "OPTIONS" {
		extra["Access-Control-Allow-Methods"] = allow
		extra["Access-Control-Max-Age"] = "600"
		extra["Allow"] = allow
		if path == "/v1/submit" {
			extra["Access-Control-Allow-Headers"] = "Content-Type"
		}
		if _, ok := extra["Access-Control-Allow-Origin"]; ok && strings.EqualFold(h.Get("Access-Control-Request-Private-Network"), "true") {
			extra["Access-Control-Allow-Private-Network"] = "true"
		}
		writeJSON(c, 204, extra, nil)
		return
	}
	code, body := s.route(target)
	writeBody(c, code, extra, body)
	s.log("gateway_request", map[string]any{"ip": ip, "path": path, "code": code})
}

func (s *Server) originAllowed(o string) bool {
	for _, a := range s.cfg.AllowOrigins {
		if a == "*" || a == o {
			return true
		}
	}
	return false
}

// clientIP is the peer address or, from a loopback peer (the local TLS
// front), the client address in ClientIPHeader. The header is read as a hop
// list, as X-Forwarded-For is written: every comma-separated entry of every
// copy of the header, in order; a proxy appends, so the rightmost entries are
// the trusted ones and a client can only prepend. The client is the
// rightmost public address (private and loopback hops are the operator's
// own proxies), or the rightmost hop if all are private. A hop that is not
// an IP address is an error (A9-M1, A9-M8).
func (s *Server) clientIP(c net.Conn, h textproto.MIMEHeader) (string, error) {
	ap, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String(), nil
	}
	if s.cfg.ClientIPHeader == "" || !ap.Addr().Unmap().IsLoopback() {
		return ap.Addr().Unmap().String(), nil
	}
	var hops []netip.Addr
	for _, v := range h.Values(s.cfg.ClientIPHeader) {
		for _, x := range strings.Split(v, ",") {
			x = strings.TrimSpace(x)
			if x == "" {
				continue
			}
			a, err := netip.ParseAddr(x)
			if err != nil {
				return "", fmt.Errorf("gateway: %s hop %q is not an IP address", s.cfg.ClientIPHeader, x)
			}
			hops = append(hops, a.Unmap())
		}
	}
	if len(hops) == 0 {
		return ap.Addr().Unmap().String(), nil
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if a := hops[i]; !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !a.IsUnspecified() {
			return a.String(), nil
		}
	}
	return hops[len(hops)-1].String(), nil
}

// rateKey is the rate-limit bucket of a client address: one bucket per IPv6
// /64 (one subscriber's allocation), one per IPv4 address (A9-M1).
func rateKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// ---------------- routes ----------------

type apiErr struct {
	code int
	msg  string
}

var errUpstream = apiErr{502, "chain node unavailable"}

// WalletQuery exposes only the three reads supported by the built-in browser wallet.
func (s *Server) WalletQuery(route string) (int, []byte) {
	if route != "tip" && !strings.HasPrefix(route, "account/") && !strings.HasPrefix(route, "name/") {
		return 404, []byte(`{"error":"unknown wallet query"}`)
	}
	return s.route("/v1/" + route)
}

// route returns the status and encoded body for path, from cache when fresh.
func (s *Server) route(target string) (int, []byte) {
	path, query, _ := strings.Cut(target, "?")
	fresh := query == "fresh=1" && strings.HasPrefix(path, "/v1/account/")
	now := s.cfg.Now()
	// Hex arguments decode case-insensitively, so they are cached under one
	// spelling: case variants of one address must not bypass the cache or
	// fill it (A9-M2).
	for _, p := range []string{"/v1/account/", "/v1/tx/"} {
		if strings.HasPrefix(path, p) {
			path = p + strings.ToLower(strings.TrimPrefix(path, p))
		}
	}
	if !fresh {
		if e, ok := s.cache.get(path, now); ok {
			return e.code, e.body
		}
	}
	var v any
	var ttl time.Duration
	var err error
	switch {
	case path == "/" || path == "/v1" || path == "/v1/":
		v, ttl = s.index(), time.Hour
	case path == "/v1/tip":
		v, err = s.tip(now) // not cached here (age_ms must be fresh); the backend caches the tip
	case path == "/v1/blocks":
		v, err = s.blocks()
		ttl = 5 * time.Second
	case path == "/v1/supply":
		v, err = s.supply() // stats.go
		ttl = 5 * time.Second
	case path == "/v1/network":
		v, err = s.network() // network.go
		ttl = 10 * time.Second
	case strings.HasPrefix(path, "/v1/account/"):
		v, err = s.account(strings.TrimPrefix(path, "/v1/account/"))
		ttl = 5 * time.Second
	case strings.HasPrefix(path, "/v1/name/"):
		var expires time.Time
		v, expires, err = s.name(strings.TrimPrefix(path, "/v1/name/"))
		ttl = 15 * time.Second
		if !expires.IsZero() {
			ttl = min(ttl, expires.Sub(now))
		}
	case strings.HasPrefix(path, "/v1/tx/"):
		v, err = s.tx(strings.TrimPrefix(path, "/v1/tx/")) // reconcile against a freshly reported nonce
	default:
		err = apiErr{404, "no such endpoint"}
	}
	code := 200
	if err != nil {
		var ae apiErr
		var nf notFound
		switch {
		case errors.As(err, &nf):
			code, v, ttl = 404, nf.body, 2*time.Second
		case errors.As(err, &ae):
			code, v, ttl = ae.code, map[string]any{"error": ae.msg}, 0 // input errors: cheap, and junk paths must not fill the cache
		default:
			s.log("gateway_upstream_error", map[string]any{"path": path, "error": err.Error()})
			code, v, ttl = errUpstream.code, map[string]any{"error": errUpstream.msg}, 2*time.Second
		}
	}
	b, merr := json.Marshal(v)
	if merr != nil || len(b) > MaxResponse {
		code, b = 502, []byte(`{"error":"response too large"}`)
	}
	if !fresh && ttl > 0 {
		s.cache.put(path, cacheEntry{code: code, body: b, exp: now.Add(ttl)}, now)
	}
	return code, b
}

func (e apiErr) Error() string { return e.msg }

type notFound struct{ body any }

func (notFound) Error() string { return "not found" }

func (s *Server) index() any {
	return map[string]any{
		"service":   "srn-gateway",
		"read_only": false,
		"endpoints": []string{"/v1/tip", "/v1/blocks", "/v1/supply", "/v1/network", "/v1/account/<64-hex address>", "/v1/name/<srn name>", "/v1/tx/<64-hex txid>", "POST /v1/submit"},
		"coin":      coinJSON(),
	}
}

func coinJSON() map[string]any {
	return map[string]any{"name": CoinName, "ticker": CoinTicker, "atoms_per_coin": strconv.FormatUint(AtomsPerCoin, 10), "decimals": Decimals}
}

func (s *Server) source() map[string]any {
	return map[string]any{"node": publicNode(s.cfg.Node), "node_id": s.cfg.NodeID,
		"trust": "one pinned full node over SRN/0.1; its view of the chain, not a proof"}
}

// publicNode is the upstream as shown to wallets: a loopback, private or
// link-local host:port says nothing useful and maps the operator's internal
// network, so only "private" is shown for it (A9-L3).
func publicNode(hp string) string {
	host, _, err := net.SplitHostPort(hp)
	if err != nil {
		host = hp
	}
	if strings.EqualFold(host, "localhost") {
		return "private"
	}
	if a, err := netip.ParseAddr(host); err == nil && (a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsUnspecified()) {
		return "private"
	}
	return hp
}

func (s *Server) tip(now time.Time) (any, error) {
	t, err := s.cfg.Backend.Tip()
	if err != nil {
		return nil, err
	}
	m := map[string]any{"chain_id": t.ChainID, "height": t.Height, "hash": t.Hash.String(), "time_ms": t.Time,
		"served_at_ms": now.UnixMilli(), "spacing_ms": t.SpacingMs, "coin": coinJSON(), "source": s.source()}
	if t.Time > 0 {
		m["age_ms"] = max(now.UnixMilli()-t.Time, 0)
	}
	if t.HasSupply {
		m["supply_atoms"] = strconv.FormatUint(t.Supply, 10)
		m["supply"] = FormatAtoms(t.Supply)
		m["base_fee_atoms"] = strconv.FormatUint(t.BaseFee, 10)
	}
	return m, nil
}

// blocks lists the newest RecentBlocks headers the gateway follows, newest
// first. Headers carry no transaction count, so none is shown.
func (s *Server) blocks() (any, error) {
	hs, ids, err := s.cfg.Backend.Recent(RecentBlocks)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(hs))
	for i := len(hs) - 1; i >= 0; i-- {
		out = append(out, map[string]any{"height": hs[i].Height, "hash": ids[i].String(), "prev": hs[i].Prev.String(),
			"time_ms": hs[i].Time, "miner": hs[i].Miner.String()})
	}
	return map[string]any{"blocks": out, "source": s.source()}, nil
}

func parseHex32(s, what string) (chain.Address, error) {
	var a chain.Address
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return a, apiErr{400, what + " must be 64 hex characters"}
	}
	copy(a[:], b)
	return a, nil
}

func accountJSON(v node.AccountView) map[string]any {
	return map[string]any{"address": v.Address.String(), "balance_atoms": strconv.FormatUint(v.Balance, 10),
		"balance": FormatAtoms(v.Balance), "nonce": v.Nonce, "nonce_text": strconv.FormatUint(v.Nonce, 10), "base_fee_atoms": strconv.FormatUint(v.BaseFee, 10), "has_public_key": len(v.Pub) > 0, "height": v.Height}
}

func (s *Server) account(arg string) (any, error) {
	a, err := parseHex32(arg, "address")
	if err != nil {
		return nil, err
	}
	v, err := s.cfg.Backend.Account(a)
	if err != nil {
		return nil, err
	}
	m := accountJSON(v)
	m["source"] = s.source()
	return m, nil
}

func (s *Server) name(arg string) (any, time.Time, error) {
	var expires time.Time
	if err := names.Valid(arg); err != nil {
		return nil, expires, apiErr{400, "not a valid SRN name"}
	}
	top := names.TopLevel(arg)
	var v *chain.NameView
	var res *names.Resolution
	var err error
	var snapshot bool
	if b, ok := s.cfg.Backend.(interface {
		NameSnapshot(string) (*chain.NameView, *names.Resolution, error)
	}); ok {
		snapshot = true
		v, res, err = b.NameSnapshot(arg)
	} else {
		v, err = s.cfg.Backend.Name(top)
	}
	if err != nil && (!snapshot || v == nil) {
		return nil, expires, err
	}
	if v == nil || v.Owner == nil || v.Status == chain.NameUnknown || v.Status == chain.NameReleased {
		st := chain.NameUnknown
		var fee uint64
		var h uint64
		if v != nil {
			st, fee, h = v.Status, v.FeePerTerm, v.Height
		}
		return nil, expires, notFound{map[string]any{"error": "name not registered", "name": arg, "top": top, "status": st,
			"fee_per_term_atoms": strconv.FormatUint(fee, 10), "fee_per_term": FormatAtoms(fee), "height": h}}
	}
	m := map[string]any{"name": arg, "top": top, "status": v.Status, "owner": v.Owner.String(),
		"registered_height": v.Registered, "expiry_height": v.Expiry, "grace_end_height": v.GraceEnd, "height": v.Height,
		"fee_per_term_atoms": strconv.FormatUint(v.FeePerTerm, 10), "names_v2": v.V2, "pending_change": v.Pending != nil,
		"source": s.source()}
	if v.V2 {
		m["key_epoch"] = v.Epoch
	} else {
		m["key_epoch"] = v.KeyEpoch
	}
	if acct, err := s.cfg.Backend.Account(*v.Owner); err == nil {
		m["owner_account"] = accountJSON(acct)
	} else {
		m["owner_account"] = nil
		s.log("gateway_upstream_error", map[string]any{"name": arg, "error": err.Error()})
	}
	entry, entryErr := v.EntryChecked()
	if !snapshot {
		res, err = s.cfg.Backend.Resolve(arg)
	}
	switch {
	case err == nil && res != nil && res.Name == arg && res.Verified && res.Record != nil &&
		entryErr == nil && res.Owner == *v.Owner && res.Height == v.Height && res.Pending == entry.Pending && res.Record.CheckOwner(entry) == nil &&
		res.Fresh(s.cfg.Now()) == nil && uint64(s.cfg.Now().Unix()) < res.Record.ServeUntil():
		expires = time.Unix(int64(res.Record.ServeUntil()), 0)
		rec := map[string]any{"verified": true, "source": "verified resolver snapshot matching chain owner and key",
			"owner": chain.Address(res.Owner).String(), "height": res.Height, "server_id": web.HostID(res.ServerID), "server_id_hex": res.ServerID.String(),
			"endpoints": capList(res.Endpoints, names.MaxEndpoints), "seq": strconv.FormatUint(res.Seq, 10)}
		if res.Record != nil {
			rec["expires_unix"] = res.Record.Expiry
		}
		m["record"], m["record_error"] = rec, ""
	case errors.Is(err, names.ErrNotFound):
		m["record"], m["record_error"] = nil, "no signed record published for this name"
	default:
		m["record"], m["record_error"] = nil, "record not verifiable right now"
		if err != nil {
			s.log("gateway_upstream_error", map[string]any{"name": arg, "error": err.Error()})
		}
	}
	return m, expires, nil
}

func capList(xs []string, n int) []string {
	if xs == nil {
		return []string{}
	}
	return xs[:min(len(xs), n)]
}

func (s *Server) tx(arg string) (any, error) {
	id, err := parseHex32(arg, "txid")
	if err != nil {
		return nil, err
	}
	st, err := s.cfg.Backend.Tx(id)
	if err != nil {
		return nil, err
	}
	return map[string]any{"txid": id.String(), "pending": st.Pending, "included": st.Included, "height": st.Height, "confirmations": st.Confs}, nil
}

// ---------------- responses ----------------

var statusText = map[int]string{200: "OK", 204: "No Content", 400: "Bad Request", 403: "Forbidden", 404: "Not Found",
	405: "Method Not Allowed", 413: "Content Too Large", 415: "Unsupported Media Type", 422: "Unprocessable Content", 429: "Too Many Requests", 431: "Request Header Fields Too Large",
	501: "Not Implemented", 502: "Bad Gateway", 503: "Service Unavailable"}

func writeJSON(w io.Writer, code int, extra map[string]string, v any) {
	var b []byte
	if v != nil {
		b, _ = json.Marshal(v)
	}
	writeBody(w, code, extra, b)
}

func writeBody(w io.Writer, code int, extra map[string]string, body []byte) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "HTTP/1.1 %d %s\r\n", code, statusText[code])
	if code != 204 {
		fmt.Fprintf(&sb, "Content-Type: application/json; charset=utf-8\r\nContent-Length: %d\r\n", len(body))
	}
	sb.WriteString("Cache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nReferrer-Policy: no-referrer\r\n" +
		"Content-Security-Policy: default-src 'none'; frame-ancestors 'none'\r\n")
	for k, v := range extra {
		fmt.Fprintf(&sb, "%s: %s\r\n", k, v)
	}
	sb.WriteString("Connection: close\r\n\r\n")
	if code != 204 {
		sb.Write(body)
	}
	io.WriteString(w, sb.String())
}

// ---------------- rate limit and cache ----------------

type bucket struct {
	tokens float64
	last   time.Time
}

type limiter struct {
	mu          sync.Mutex
	rate, burst float64 // tokens per second, bucket size
	b           map[string]*bucket
}

const maxBuckets = 8192

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	bk := l.b[key]
	if bk == nil {
		if len(l.b) >= maxBuckets {
			// Drop refilled buckets (they hold no state). If none is refilled,
			// evict the fullest one only: wiping the table would hand every
			// rate-limited client a fresh burst (A9-M1).
			var fullest string
			most := -1.0
			for k, v := range l.b {
				t := v.tokens + now.Sub(v.last).Seconds()*l.rate
				if t >= l.burst {
					delete(l.b, k)
				} else if t > most {
					fullest, most = k, t
				}
			}
			if len(l.b) >= maxBuckets {
				delete(l.b, fullest)
			}
		}
		bk = &bucket{tokens: l.burst, last: now}
		l.b[key] = bk
	}
	bk.tokens = min(l.burst, bk.tokens+now.Sub(bk.last).Seconds()*l.rate)
	bk.last = now
	if bk.tokens < 1 {
		return false
	}
	bk.tokens--
	return true
}

type cacheEntry struct {
	code int
	body []byte
	exp  time.Time
}

type respCache struct {
	mu sync.Mutex
	m  map[string]cacheEntry
}

const maxCache = 4096

func (c *respCache) get(k string, now time.Time) (cacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || !now.Before(e.exp) {
		return cacheEntry{}, false
	}
	return e, true
}

func (c *respCache) put(k string, e cacheEntry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; !ok && len(c.m) >= maxCache {
		// Drop expired entries; if none, one arbitrary entry (map order is
		// random), never the whole cache (A9-M2).
		for key, x := range c.m {
			if now.After(x.exp) {
				delete(c.m, key)
			}
		}
		if len(c.m) >= maxCache {
			for key := range c.m {
				delete(c.m, key)
				break
			}
		}
	}
	c.m[k] = e
}
