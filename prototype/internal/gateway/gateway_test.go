package gateway

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
)

type fakeBackend struct {
	tip      Tip
	accounts map[chain.Address]uint64
	names    map[string]*chain.NameView
	records  map[string]*names.Resolution
	calls    int
}

func (f *fakeBackend) Tip() (Tip, error) { f.calls++; return f.tip, nil }
func (f *fakeBackend) Account(a chain.Address) (node.AccountView, error) {
	f.calls++
	return node.AccountView{Address: a, Account: chain.Account{Balance: f.accounts[a], Nonce: 7}, Height: f.tip.Height}, nil
}
func (f *fakeBackend) Name(top string) (*chain.NameView, error) {
	f.calls++
	if v, ok := f.names[top]; ok {
		return v, nil
	}
	return &chain.NameView{Name: top, Status: chain.NameUnknown, Height: f.tip.Height, FeePerTerm: chain.Coin}, nil
}
func (f *fakeBackend) Resolve(name string) (*names.Resolution, error) {
	f.calls++
	if r, ok := f.records[name]; ok {
		return r, nil
	}
	return nil, names.ErrNotFound
}
func (f *fakeBackend) Tx(id chain.Hash) (node.TxStatus, error) {
	f.calls++
	return node.TxStatus{Included: true, Height: 40, Confs: 3}, nil
}

func (f *fakeBackend) Recent(n int) ([]chain.Header, []chain.Hash, error) {
	f.calls++
	var hs []chain.Header
	var ids []chain.Hash
	for h := uint64(1); h <= f.tip.Height; h++ {
		hs = append(hs, chain.Header{ChainID: "srn-test", Height: h, Time: int64(h) * 5000, Miner: owner})
		ids = append(ids, chain.Hash{byte(h)})
	}
	k := max(len(hs)-n, 0)
	return hs[k:], ids[k:], nil
}

var owner = chain.Address{0x5c, 0x23}

func newFake() *fakeBackend {
	var srv ident.ID
	srv[0] = 0xb9
	return &fakeBackend{
		tip:      Tip{ChainID: "srn-test", Height: 42, Hash: chain.Hash{1}, Time: 1_000_000, SpacingMs: 5000, Supply: 107614913238, BaseFee: 1, HasSupply: true},
		accounts: map[chain.Address]uint64{owner: 77213845799},
		names: map[string]*chain.NameView{"post": {Name: "post", ChainID: "srn-test", KeyPub: []byte{7}, Status: chain.NameActive, Owner: &owner, Expiry: 528284,
			GraceEnd: 657884, Registered: 2684, KeyEpoch: 2684, Height: 42, FeePerTerm: 5 * chain.Coin}},
		records: map[string]*names.Resolution{"post": {Name: "post", Owner: owner, Height: 42, ServerID: srv, Endpoints: []string{"129.203.158.81:47102"}, Seq: 9, Verified: true,
			Record: &names.Record{ChainID: "srn-test", KeyPub: []byte{7}, Epoch: 2684, Expiry: 1797151116}}},
	}
}

func newServer(be Backend, mod func(*Config)) *Server {
	cfg := Config{Backend: be, AllowOrigins: []string{"https://wallet.example.pages.dev"}, Node: "203.0.113.1:47100", NodeID: "fce1",
		Now: func() time.Time { return time.UnixMilli(1_004_000) }}
	if mod != nil {
		mod(&cfg)
	}
	return New(cfg)
}

// do sends raw bytes over a pipe and parses the reply with net/http's reader
// (test-only: the gateway itself never imports net/http).
func do(t *testing.T, s *Server, raw string) (*http.Response, map[string]any) {
	t.Helper()
	cli, srv := net.Pipe()
	go s.Handle(srv)
	go func() { io.WriteString(cli, raw) }()
	cli.SetDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(cli), nil)
	if err != nil {
		t.Fatalf("no response to %q: %v", raw[:min(len(raw), 60)], err)
	}
	b, _ := io.ReadAll(resp.Body)
	cli.Close()
	var m map[string]any
	if len(b) > 0 {
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("body is not JSON: %q", b)
		}
		if resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
		}
	}
	return resp, m
}

func get(t *testing.T, s *Server, path string, hdr ...string) (*http.Response, map[string]any) {
	return do(t, s, "GET "+path+" HTTP/1.1\r\nHost: gw\r\n"+strings.Join(hdr, "")+"\r\n")
}

func TestFormatAtoms(t *testing.T) {
	if Decimals != 8 {
		t.Fatalf("decimals %d", Decimals)
	}
	for a, want := range map[uint64]string{0: "0.00000000", 1: "0.00000001", 77213845799: "772.13845799", 18446744073709551615: "184467440737.09551615"} {
		if got := FormatAtoms(a); got != want {
			t.Errorf("FormatAtoms(%d) = %s, want %s", a, got, want)
		}
	}
}

func TestJSONShapes(t *testing.T) {
	be := newFake()
	s := newServer(be, nil)

	r, m := get(t, s, "/v1/tip")
	if r.StatusCode != 200 || m["height"] != 42.0 || m["age_ms"] != 4000.0 || m["supply_atoms"] != "107614913238" || m["supply"] != "1076.14913238" {
		t.Fatalf("tip: %d %v", r.StatusCode, m)
	}
	coin := m["coin"].(map[string]any)
	if coin["name"] != CoinName || coin["ticker"] != CoinTicker || coin["atoms_per_coin"] != "100000000" || coin["decimals"] != 8.0 {
		t.Fatalf("coin: %v", coin)
	}
	if r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("X-Content-Type-Options") != "nosniff" || !r.Close {
		t.Fatalf("headers: %v", r.Header)
	}

	r, m = get(t, s, "/v1/account/"+owner.String())
	if r.StatusCode != 200 || m["balance_atoms"] != "77213845799" || m["balance"] != "772.13845799" || m["nonce"] != 7.0 || m["address"] != owner.String() {
		t.Fatalf("account: %d %v", r.StatusCode, m)
	}

	r, m = get(t, s, "/v1/name/blog.post") // a subname reports its top-level name's owner
	rec, _ := m["record"].(map[string]any)
	if r.StatusCode != 200 || m["top"] != "post" || m["owner"] != owner.String() || m["expiry_height"] != 528284.0 ||
		m["owner_account"].(map[string]any)["balance"] != "772.13845799" || rec != nil || m["record_error"] == "" {
		t.Fatalf("name blog.post: %d %v", r.StatusCode, m)
	}
	r, m = get(t, s, "/v1/name/post")
	rec, _ = m["record"].(map[string]any)
	if r.StatusCode != 200 || rec["verified"] != true || len(rec["server_id"].(string)) != 52 || rec["seq"] != "9" || rec["expires_unix"] != 1797151116.0 {
		t.Fatalf("name post: %d %v", r.StatusCode, m)
	}

	r, m = get(t, s, "/v1/name/nosuch")
	if r.StatusCode != 404 || m["status"] != "unknown" || m["fee_per_term"] != "1.00000000" {
		t.Fatalf("unregistered name: %d %v", r.StatusCode, m)
	}

	r, m = get(t, s, "/v1/tx/"+strings.Repeat("ab", 32))
	if r.StatusCode != 200 || m["included"] != true || m["confirmations"] != 3.0 {
		t.Fatalf("tx: %d %v", r.StatusCode, m)
	}

	for path, code := range map[string]int{"/v1/account/xyz": 400, "/v1/account/" + strings.Repeat("0", 63): 400, "/v1/name/Bad_Name": 400,
		"/v1/tx/zz": 400, "/v2/tip": 404, "/v1/": 200, "/v1/tip?x=1": 200} {
		if r, m := get(t, s, path); r.StatusCode != code {
			t.Errorf("%s: %d %v, want %d", path, r.StatusCode, m, code)
		}
	}
}

func TestCacheSparesBackend(t *testing.T) {
	be := newFake()
	s := newServer(be, nil)
	get(t, s, "/v1/account/"+owner.String())
	n := be.calls
	get(t, s, "/v1/account/"+owner.String())
	if be.calls != n {
		t.Fatal("second account lookup within the TTL reached the backend")
	}
	get(t, s, "/v1/account/zz")
	get(t, s, "/v1/account/zz")
	if len(s.cache.m) != 1 {
		t.Fatalf("input errors were cached: %d entries", len(s.cache.m))
	}
}

func TestFreshAccountBypassesCachedZero(t *testing.T) {
	be := newFake()
	s := newServer(be, nil)
	path := "/v1/account/" + owner.String()
	be.accounts[owner] = 0
	get(t, s, path)
	be.accounts[owner] = 1
	if _, m := get(t, s, path); m["balance_atoms"] != "0" {
		t.Fatal("ordinary read did not exercise the cached zero")
	}
	if r, m := get(t, s, path+"?fresh=1"); r.Header.Get("Cache-Control") != "no-store" || m["balance_atoms"] != "1" {
		t.Fatalf("fresh account returned %v", m)
	}
}

func TestResponseCap(t *testing.T) {
	be := newFake()
	be.names["huge"] = &chain.NameView{Name: "huge", Status: strings.Repeat("x", MaxResponse), Owner: &owner}
	r, m := get(t, newServer(be, nil), "/v1/name/huge")
	if r.StatusCode != 502 || m["error"] != "response too large" {
		t.Fatalf("%d %v", r.StatusCode, m)
	}
}

func TestParserLimits(t *testing.T) {
	s := newServer(newFake(), nil)
	cases := []struct {
		name, raw string
		code      int
	}{
		{"head over cap", "GET /v1/tip HTTP/1.1\r\nX-Pad: " + strings.Repeat("a", MaxHead) + "\r\n\r\n", 431},
		{"absolute form", "GET http://evil/v1/tip HTTP/1.1\r\n\r\n", 400},
		{"bad version", "GET /v1/tip HTTP/2.0\r\n\r\n", 400},
		{"extra space", "GET  /v1/tip HTTP/1.1\r\n\r\n", 400},
		{"header name with space", "GET /v1/tip HTTP/1.1\r\nOrigin : x\r\n\r\n", 400},
		{"content-length body", "GET /v1/tip HTTP/1.1\r\nContent-Length: 5\r\n\r\nhello", 413},
		{"chunked body", "GET /v1/tip HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n", 501},
		{"conflicting lengths", "GET /v1/tip HTTP/1.1\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\n", 400},
	}
	for _, c := range cases {
		if r, m := do(t, s, c.raw); r.StatusCode != c.code {
			t.Errorf("%s: %d %v, want %d", c.name, r.StatusCode, m, c.code)
		}
	}
}

func TestMethods(t *testing.T) {
	s := newServer(newFake(), nil)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "HEAD", "CONNECT", "TRACE"} {
		r, _ := do(t, s, m+" /v1/tip HTTP/1.1\r\nContent-Length: 0\r\n\r\n")
		if r.StatusCode != 405 || r.Header.Get("Allow") != "GET, OPTIONS" {
			t.Errorf("%s: %d allow=%q", m, r.StatusCode, r.Header.Get("Allow"))
		}
	}
	r, _ := do(t, s, "OPTIONS /v1/tip HTTP/1.1\r\nOrigin: https://wallet.example.pages.dev\r\nAccess-Control-Request-Method: GET\r\n\r\n")
	if r.StatusCode != 204 || r.Header.Get("Access-Control-Allow-Methods") != "GET, OPTIONS" ||
		r.Header.Get("Access-Control-Allow-Origin") != "https://wallet.example.pages.dev" {
		t.Fatalf("preflight: %d %v", r.StatusCode, r.Header)
	}
}

func TestCORS(t *testing.T) {
	s := newServer(newFake(), nil)
	r, _ := get(t, s, "/v1/tip", "Origin: https://wallet.example.pages.dev\r\n")
	if r.StatusCode != 200 || r.Header.Get("Access-Control-Allow-Origin") != "https://wallet.example.pages.dev" || r.Header.Get("Vary") != "Origin" {
		t.Fatalf("allowed origin: %d %v", r.StatusCode, r.Header)
	}
	for _, o := range []string{"https://evil.example", "https://wallet.example.pages.dev.evil.example", "null", "http://wallet.example.pages.dev"} {
		r, m := get(t, s, "/v1/tip", "Origin: "+o+"\r\n")
		if r.StatusCode != 403 || r.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("origin %s: %d %v", o, r.StatusCode, m)
		}
	}
	r, _ = get(t, s, "/v1/tip") // curl, server-side callers: no Origin, no CORS header
	if r.StatusCode != 200 || r.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("no origin: %d %v", r.StatusCode, r.Header)
	}
	any := newServer(newFake(), func(c *Config) { c.AllowOrigins = []string{"*"} })
	if r, _ := get(t, any, "/v1/tip", "Origin: https://x.example\r\n"); r.StatusCode != 200 {
		t.Fatalf("wildcard: %d", r.StatusCode)
	}
}

func TestRateLimit(t *testing.T) {
	now := time.UnixMilli(1_004_000)
	s := newServer(newFake(), func(c *Config) { c.RatePerMin, c.Burst, c.Now = 60, 3, func() time.Time { return now } })
	for i := 0; i < 3; i++ {
		if r, _ := get(t, s, "/v1/tip"); r.StatusCode != 200 {
			t.Fatalf("request %d: %d", i, r.StatusCode)
		}
	}
	r, _ := get(t, s, "/v1/tip", "Origin: https://wallet.example.pages.dev\r\n")
	if r.StatusCode != 429 || r.Header.Get("Retry-After") == "" || r.Header.Get("Access-Control-Allow-Origin") == "" {
		t.Fatalf("over burst: %d %v", r.StatusCode, r.Header)
	}
	now = now.Add(time.Second) // 60/min refills one token a second
	if r, _ := get(t, s, "/v1/tip"); r.StatusCode != 200 {
		t.Fatalf("after refill: %d", r.StatusCode)
	}
}

// The client-IP header counts only from loopback peers (a local TLS front).
func TestClientIPHeader(t *testing.T) {
	s := newServer(newFake(), func(c *Config) { c.ClientIPHeader = "CF-Connecting-IP" })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, _ := ln.Accept()
		h := make(map[string][]string)
		h["Cf-Connecting-Ip"] = []string{"198.51.100.7"}
		if got, _ := s.clientIP(c, h); got != "198.51.100.7" {
			t.Errorf("loopback peer: %s", got)
		}
		c.Close()
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	time.Sleep(100 * time.Millisecond)
	cli, srv := net.Pipe() // a non-IP peer address: the header is ignored
	defer cli.Close()
	if got, _ := s.clientIP(srv, map[string][]string{"Cf-Connecting-Ip": {"198.51.100.7"}}); got == "198.51.100.7" {
		t.Fatal("header trusted from a non-loopback peer")
	}
}

// fakeChain answers the follower's RPCs like a node built before
// p2p.headers_after existed.
type fakeChain struct{ hs []chain.Header } // hs[0] is genesis

func linked(from []chain.Header, n int, salt int64) []chain.Header {
	hs := append([]chain.Header(nil), from...)
	for len(hs) < n {
		p := hs[len(hs)-1]
		hs = append(hs, chain.Header{ChainID: "srn-test", Height: p.Height + 1, Prev: p.Hash(), Time: int64(p.Height+1)*5000 + salt})
	}
	return hs
}

func (f *fakeChain) rpc(op string, req, resp any) error {
	var out any
	switch op {
	case "p2p.headers_after":
		return &netx.RemoteError{Msg: "p2p: unknown op"}
	case "p2p.blocks_after":
		loc := req.(map[string]any)["locator"].([]chain.Hash)
		start := 1
	find:
		for _, h := range loc {
			for i, x := range f.hs {
				if x.Hash() == h {
					start = i + 1
					break find
				}
			}
		}
		var bs []chain.Block
		for i := start; i < len(f.hs) && len(bs) < req.(map[string]any)["max"].(int); i++ {
			bs = append(bs, chain.Block{Header: f.hs[i]})
		}
		out = bs
	case "chain.tip":
		t := f.hs[len(f.hs)-1]
		out = map[string]any{"height": t.Height, "hash": t.Hash(), "supply": 500, "base_fee": 1}
	default:
		return errors.New("unexpected op " + op)
	}
	b, _ := json.Marshal(out)
	return json.Unmarshal(b, resp)
}

func TestHeaderFollower(t *testing.T) {
	fc := &fakeChain{hs: linked([]chain.Header{{ChainID: "srn-test"}}, 201, 0)}
	s := &SRN{rpcHook: fc.rpc}
	check := func(what string) {
		t.Helper()
		s.tipAt = time.Time{}
		tip, err := s.Tip()
		want := fc.hs[len(fc.hs)-1]
		if err != nil || tip.Height != want.Height || tip.Hash != want.Hash() || tip.Time != want.Time || !tip.HasSupply || tip.SpacingMs != 5000 {
			t.Fatalf("%s: %+v %v, want height %d", what, tip, err, want.Height)
		}
		if len(s.hdrs) > keepHeaders {
			t.Fatalf("%s: kept %d headers", what, len(s.hdrs))
		}
	}
	check("initial sync (blocks_after fallback, 4 batches)")
	if !s.noHeaderOp {
		t.Fatal("fallback not remembered")
	}
	fc.hs = linked(fc.hs, 230, 0)
	check("extension")
	fc.hs = linked(fc.hs[:225], 228, 1) // 5-block reorg inside the locator window
	check("short reorg")
	fc.hs = linked(fc.hs[:100], 240, 2) // deeper than keepHeaders: resync from genesis
	check("deep reorg")
}

func TestBlocks(t *testing.T) {
	be := newFake()
	s := newServer(be, nil)
	resp, m := get(t, s, "/v1/blocks")
	bs, _ := m["blocks"].([]any)
	if resp.StatusCode != 200 || len(bs) != RecentBlocks {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	first, last := bs[0].(map[string]any), bs[len(bs)-1].(map[string]any)
	if first["height"] != float64(42) || last["height"] != float64(42-RecentBlocks+1) || first["hash"] != (chain.Hash{42}).String() || first["miner"] != owner.String() {
		t.Fatalf("order or fields: first %v last %v", first, last)
	}
	calls := be.calls
	get(t, s, "/v1/blocks")
	if be.calls != calls {
		t.Fatal("/v1/blocks not cached")
	}
}

func TestSRNRecent(t *testing.T) {
	fc := &fakeChain{hs: linked([]chain.Header{{ChainID: "srn-test"}}, 101, 0)}
	s := &SRN{rpcHook: fc.rpc}
	hs, ids, err := s.Recent(RecentBlocks)
	if err != nil || len(hs) != RecentBlocks || len(ids) != RecentBlocks {
		t.Fatalf("%d %d %v", len(hs), len(ids), err)
	}
	want := fc.hs[len(fc.hs)-1]
	if hs[len(hs)-1].Height != want.Height || ids[len(ids)-1] != want.Hash() || hs[0].Height != want.Height-RecentBlocks+1 {
		t.Fatalf("got heights %d..%d", hs[0].Height, hs[len(hs)-1].Height)
	}
}

func TestWalletQuery(t *testing.T) {
	s := newServer(newFake(), nil)
	for _, tc := range []struct {
		path  string
		code  int
		field string
	}{
		{"tip", 200, "coin"}, {"account/" + owner.String(), 200, "balance_atoms"},
		{"name/post", 200, "record"}, {"name/absent", 404, "status"},
		{"account/12", 400, "error"}, {"name/a.self", 400, "error"}, {"name/a/b", 400, "error"},
		{"tx/" + owner.String(), 404, "error"}, {"tip?x", 404, "error"},
	} {
		code, body := s.WalletQuery(tc.path)
		var result map[string]any
		if code != tc.code || json.Unmarshal(body, &result) != nil || result[tc.field] == nil {
			t.Errorf("%q returned %d %s", tc.path, code, body)
		}
		if code == 200 {
			_, expected := s.route("/v1/" + tc.path)
			if string(expected) != string(body) {
				t.Errorf("%s differs from gateway JSON", tc.path)
			}
		}
	}
}
