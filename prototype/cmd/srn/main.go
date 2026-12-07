// Command srn runs SRN nodes (chain, relay, agent) and the independent log verifier.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"net"
	"path/filepath"
	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/gateway"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/relay"
	"srn/internal/verify"
	"srn/internal/web"
)

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  srn keygen    -names a,b -keys DIR
  srn id        -name NODE -keys DIR
  srn web       -name NODE (-dir DIR | -upstream host:port) [-seed host:port -seed-id hex]
  srn status    -addr host:port (-id hex | -name NODE) [-account ADDRESS]
  srn transfer  -from WALLET -to ADDRESS -amount COINS -node host:port -node-id hex
  srn genesis   -out params.json -names a,b,r,chain -alloc a=100,b=1,r=1
  srn chain     -name chain -listen 127.0.0.1:0 -params p.json -log chain.log -dump chain.json
  srn web       -name mysite [-nat] (-dir ./site | -upstream host:port) -seed host:port -seed-id hex
  srn relay     -name relay -listen ... -params ... -log ... -seed-name chain -seed host:port -price 20
  srn agent     -name b -brain claude|stub:x -capability qa.answer ... (server)
  srn agent     -name a -brain claude -capability qa.answer -task "topic" -questions 3 [-target <root id>] ... (client)
  srn refund    (-list | -open-txid HEX [-refund-max-fee BASE_UNITS]) -keys DIR -name WALLET -params FILE -seed host:port -seed-id hex
  srn mcp       -keys DIR -name WALLET -seed host:port -seed-id hex [-max-spend 5] [-allow-ask] [-allow-send]
  srn fetch     [-seed host:port -seed-id hex] [-md] [-verify] srn://<id or name>/path
  srn verify-proof FILE   (check a response saved with srn fetch -save-proof)
  srn search    -crawl|-serve|-q ...   (srn search -h: crawl srn:// sites, serve the search site, query the index)
  srn proxy     -listen 127.0.0.1:8118 -seed host:port -seed-id hex   (env SRN_BRIDGE_TOKEN required; path form /<id or name>/...)
  srn gateway   -listen 127.0.0.1:8090 -seed host:port -seed-id hex -allow-origin https://x.pages.dev   (JSON API for chain reads and signed transfers)
  srn name commit|reveal|renew|min-seq|policy|cancel|delegate|publish|set-record|resolve ...   (srn name -h)
  srn verify-log -dir run/`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "keygen":
		fs := flag.NewFlagSet("keygen", flag.ExitOnError)
		fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory")
		names := fs.String("names", "", "comma-separated node names")
		fs.Parse(os.Args[2:])
		for _, n := range strings.Split(*names, ",") {
			if _, err := agent.Keygen(n); err != nil {
				fail(err)
			}
		}
	case "genesis":
		genesis(os.Args[2:])
	case "refund":
		if err := walletCommand("refund", os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fail(err)
		}
	case "mcp":
		if err := mcpCmd(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fail(err)
		}
	case "fetch":
		fs := flag.NewFlagSet("fetch", flag.ExitOnError)
		seedAddr := fs.String("seed", "", "DHT seed host:port (to resolve srn://<id> without @host)")
		seedID := fs.String("seed-id", "", "seed root id (hex)")
		chainAddr := fs.String("chain", "", "full node for name resolution host:port (default: the seed)")
		chainID := fs.String("chain-id", "", "that full node's root id (hex)")
		verbose := fs.Bool("v", false, "print response headers")
		asMD := fs.Bool("md", false, "ask for the Markdown form (Accept: text/markdown); an HTML answer from an older server is converted here")
		verifySig := fs.Bool("verify", false, "check the response's Srn-Content-Sig against the server's handshake certificate (exit 1 if missing or bad)")
		saveProof := fs.String("save-proof", "", "write the signed response and the server's certificate to this file (implies -verify; check later with srn verify-proof)")
		spv := spvFlags(fs)
		fs.Parse(os.Args[2:])
		u, err := web.ParseURL(fs.Arg(0))
		if err != nil {
			fail(err)
		}
		cn, err := spv.connect(*seedAddr, *seedID, *chainAddr, *chainID)
		if err != nil {
			fail(err)
		}
		var resolveName web.NameResolver
		if cn.Names != nil {
			resolveName = cn.Names.Resolve
		}
		var o web.FetchOptions
		if *asMD {
			o.Accept = "text/markdown, text/plain;q=0.5"
		}
		resp, err := web.FetchWith(cn.Sess, u, cn.ResolveID, resolveName, o)
		if err != nil {
			fail(err)
		}
		verifyErr := error(nil)
		if *verifySig || *saveProof != "" {
			if sig, err := web.VerifyResponse(resp); err != nil {
				verifyErr = err
				fmt.Fprintf(os.Stderr, "content signature: FAILED: %v\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "content signature: ok (server %s, signed %s, body sha3-256 %x)\n",
					web.HostID(sig.Host), time.Unix(sig.Time, 0).UTC().Format(time.RFC3339), sig.BodyHash[:8])
			}
		}
		if *verbose {
			fmt.Fprintf(os.Stderr, "%s\n", resp.Status)
			for k, v := range resp.Header {
				fmt.Fprintf(os.Stderr, "%s: %s\n", k, strings.Join(v, ", "))
			}
			fmt.Fprintf(os.Stderr, "(verified server identity %s; SRN session %s)\n", resp.PeerID, resp.Session)
			if resp.VerifiedName != "" {
				fmt.Fprintf(os.Stderr, "(verified name %s -> %s; %s)\n", resp.VerifiedName, web.HostID(resp.PeerID), cn.NameMode())
			}
			fmt.Fprintln(os.Stderr)
		}
		if verifyErr != nil { // never hand unverified content to a pipe that asked for verified content
			os.Exit(1)
		}
		if *saveProof != "" {
			pf, err := web.NewProofFile(u.String(), resp)
			if err != nil {
				fail(err)
			}
			b, _ := json.MarshalIndent(pf, "", "  ")
			if err := os.WriteFile(*saveProof, append(b, '\n'), 0o644); err != nil {
				fail(err)
			}
			fmt.Fprintf(os.Stderr, "proof written to %s\n", *saveProof)
		}
		body := resp.Body
		if *asMD {
			if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt == "text/html" {
				// Older servers ignore Accept: convert here. This copy is not
				// what the server signed (the signature covers the HTML).
				body = []byte(web.ConvertHTML(resp.Body, u.String()).Markdown)
				fmt.Fprintln(os.Stderr, "(server sent HTML; converted to Markdown by this client)")
			}
		}
		os.Stdout.Write(body)
	case "proxy":
		fs := flag.NewFlagSet("proxy", flag.ExitOnError)
		listen := fs.String("listen", "127.0.0.1:8118", "local address for browsers (keep it on localhost)")
		seedAddr := fs.String("seed", "", "DHT seed host:port")
		seedID := fs.String("seed-id", "", "seed root id (hex)")
		hints := fs.String("hint", "", "id=host:port,... static endpoints")
		walletKeys := fs.String("wallet-keys", "", "enable native wallet controls for this local key directory")
		walletMax := fs.String("wallet-max", "10", "maximum LTX per transfer including the fee")
		tokenStdin := fs.Bool("token-stdin", false, "read the 64-character lowercase hex bridge token and LF from stdin")
		parentStdin := fs.Bool("parent-stdin", false, "exit when stdin closes (for a parent app such as SRN Browser)")
		allowPrivate := fs.Bool("allow-private", false, "dial DHT endpoints on loopback/private/link-local addresses (local testnets only)")
		chainAddr := fs.String("chain", "", "full node for name resolution host:port (default: the seed)")
		chainID := fs.String("chain-id", "", "that full node's root id (hex)")
		noToken := fs.Bool("insecure-no-token", false, "run without SRN_BRIDGE_TOKEN: any local program or web page can use the bridge (local diagnostics only)")
		spv := spvFlags(fs)
		fs.Parse(os.Args[2:])
		token := os.Getenv("SRN_BRIDGE_TOKEN")
		os.Unsetenv("SRN_BRIDGE_TOKEN")
		if *tokenStdin {
			var line [65]byte
			if _, err := io.ReadFull(os.Stdin, line[:]); err != nil || line[64] != '\n' || !web.ChallengeToken(string(line[:64])) {
				fail(errors.New("proxy: invalid token on stdin"))
			}
			token = string(line[:64])
		}
		if token == "" && !*noToken {
			fail(errors.New("proxy: set SRN_BRIDGE_TOKEN to a random secret (authenticate using SRNAUTH1 or the legacy Srn-Bridge-Token header); without it any web page in a local browser could use the bridge. -insecure-no-token overrides this for local diagnostics"))
		}
		if token != "" && (len(token) < 32 || strings.Trim(token, "0123456789abcdefABCDEF") != "") {
			fail(errors.New("proxy: bridge token must contain at least 32 hexadecimal characters"))
		}
		if token != "" && !web.ChallengeToken(token) {
			fmt.Fprintln(os.Stderr, "proxy: warning: SRNAUTH disabled for this token; only legacy HTTP authentication is available")
		}
		if *parentStdin {
			go func() { io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
		}
		cn, err := spv.connect(*seedAddr, *seedID, *chainAddr, *chainID)
		if err != nil {
			fail(err)
		}
		p := &web.Proxy{Session: cn.Session, Resolve: cn.ResolveIDContext, Hints: map[ident.ID]string{}, Token: token, AllowPrivate: *allowPrivate}
		if cn.Names != nil {
			p.ResolveName = cn.Names.ResolveContext
			addr, id := *chainAddr, *chainID
			if addr == "" {
				addr, id = *seedAddr, *seedID
			}
			peer, err := ident.ParseID(id)
			if err != nil {
				fail(errors.New("proxy: invalid chain node identity"))
			}
			dial := func(ctx context.Context) (*netx.Client, error) {
				sess, err := cn.Session()
				if err != nil {
					return nil, err
				}
				conn, err := netx.DialContext(ctx, addr, sess, &peer, nil, agent.WalletCallTimeout)
				if err != nil {
					return nil, err
				}
				return &netx.Client{C: conn, Timeout: agent.WalletCallTimeout}, nil
			}
			type reader struct {
				backend *gateway.SRN
				server  *gateway.Server
			}
			readers := sync.Pool{New: func() any {
				be := &gateway.SRN{Addr: addr, ID: id, Resolver: cn.Names, Snapshot: cn.NameSnapshot}
				return &reader{be, gateway.New(gateway.Config{Backend: be, Node: addr, NodeID: id})}
			}}
			lease := func(ctx context.Context) (*reader, func()) {
				r := readers.Get().(*reader)
				release := r.backend.BindWallet(ctx, dial)
				return r, func() { release(); readers.Put(r) }
			}
			p.ChainQuery = func(ctx context.Context, route string) (int, []byte) {
				r, done := lease(ctx)
				defer done()
				return r.server.WalletQuery(route)
			}
			if *walletKeys != "" {
				limit, err := baseUnits(*walletMax)
				if err != nil || limit == 0 || !filepath.IsAbs(*walletKeys) || !web.ChallengeToken(token) {
					fail(errors.New("proxy: invalid native wallet settings"))
				}
				wallet := browserWallet{network: "srn-localnet-1", directory: *walletKeys, limit: limit, token: token, connect: dial}
				p.WalletControl = func(ctx context.Context, op string, body []byte) (int, []byte) {
					r, done := lease(ctx)
					defer done()
					return wallet.handle(ctx, op, body, r.backend)
				}
			}
		}
		for _, kv := range strings.Split(*hints, ",") {
			if k, v, ok := strings.Cut(kv, "="); ok {
				id, err := web.ParseHostID(k)
				if err != nil {
					fail(err)
				}
				p.Hints[id] = v
			}
		}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			fail(err)
		}
		addr := ln.Addr().String()
		fmt.Printf("SRN browser bridge on http://%s  (path form: http://%s/<server id>/ ; proxy form: http://<id>.srn/)\n", addr, addr)
		fmt.Printf("SRN names: %s\n", cn.NameMode())
		fail(p.Serve(ln))
	case "gateway":
		gatewayCmd(os.Args[2:])
	case "web":
		runNode("web", os.Args[2:])
	case "search":
		searchCmd(os.Args[2:])
	case "chain", "relay", "agent":
		runNode(os.Args[1], os.Args[2:])
	case "id":
		fs := flag.NewFlagSet("id", flag.ExitOnError)
		fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory")
		name := fs.String("name", "", "node name")
		fs.Parse(os.Args[2:])
		b, err := os.ReadFile(filepath.Join(agent.KeysDir, *name+".pub.json"))
		if err != nil {
			fail(err)
		}
		fmt.Println(string(b))
	case "transfer":
		fs := flag.NewFlagSet("transfer", flag.ExitOnError)
		fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory holding the sender's seed")
		from := fs.String("from", "", "sender node name (its wallet pays)")
		to := fs.String("to", "", "destination address (hex)")
		amount := fs.String("amount", "", "coins (up to eight decimal places)")
		node := fs.String("node", "", "chain node host:port")
		nodeID := fs.String("node-id", "", "chain node root id (hex)")
		paramsPath := fs.String("params", "params.json", "")
		wait := fs.Bool("wait", true, "wait for confirmations")
		fs.Parse(os.Args[2:])
		p, err := agent.LoadParams(*paramsPath)
		if err != nil {
			fail(err)
		}
		txid, err := agent.Transfer(p, *from, *node, *nodeID, *to, *amount, *wait)
		if err != nil {
			fail(err)
		}
		fmt.Println("txid", txid)
	case "name":
		nameCmd(os.Args[2:])
	case "status":
		fs := flag.NewFlagSet("status", flag.ExitOnError)
		fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory (public info of the target)")
		name := fs.String("name", "", "target node name (for its pinned identity)")
		addr := fs.String("addr", "", "target host:port")
		id := fs.String("id", "", "target root id (hex) instead of -name")
		account := fs.String("account", "", "also print the balance of this address")
		fs.Parse(os.Args[2:])
		h, hash, bal, err := agent.QueryStatus(*name, *id, *addr, *account)
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s height=%d tip=%s", *name, h, hash)
		if *account != "" {
			fmt.Printf(" balance=%d", bal)
		}
		fmt.Println()
	case "verify-proof":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: srn verify-proof FILE   (a file from srn fetch -save-proof)")
			os.Exit(2)
		}
		b, err := os.ReadFile(os.Args[2])
		if err != nil {
			fail(err)
		}
		var pf web.ProofFile
		if err := json.Unmarshal(b, &pf); err != nil {
			fail(err)
		}
		sig, err := pf.Verify()
		if err != nil {
			fail(fmt.Errorf("proof does not verify: %w", err))
		}
		// The URL is how the response was fetched (a name is not signed);
		// the signature covers the server id, target, status, type and body.
		fmt.Printf("ok: server %s signed at %s: target %s, status %d, %s, %d bytes, sha3-256 %x\n(fetched as %s; the name in it is not part of the signature)\n",
			web.HostID(sig.Host), time.Unix(sig.Time, 0).UTC().Format(time.RFC3339), termSafe(pf.Target), pf.Status, termSafe(pf.ContentType),
			len(pf.Body), sig.BodyHash, termSafe(pf.URL))
	case "verify-log":
		fs := flag.NewFlagSet("verify-log", flag.ExitOnError)
		dir := fs.String("dir", "run", "run directory with *.log and chain.json")
		fs.Parse(os.Args[2:])
		ok := verify.Run(*dir, os.Stdout)
		if !ok {
			os.Exit(1)
		}
	default:
		usage()
	}
}

func genesis(args []string) {
	fs := flag.NewFlagSet("genesis", flag.ExitOnError)
	out := fs.String("out", "params.json", "")
	alloc := fs.String("alloc", "", "name=coins,... (names in -keys)")
	allocAddr := fs.String("alloc-addr", "", "address=coins,... (for a public testnet genesis)")
	fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory (public info)")
	edge := fs.Uint("edge-bits", 15, "PoW graph size log2")
	cyc := fs.Int("cycle", 12, "PoW cycle length")
	spacing := fs.Int64("spacing-ms", 1000, "target block spacing")
	halflife := fs.Int64("halflife-ms", 0, "ASERT half-life (default: 20 s for spacing <= 1 s, else 30 x spacing, e.g. 1 h for 120 s blocks)")
	v2h := fs.Int64("names-v2-height", 0, "SRN Names v0.2 activation height (-1: leave it out, chain stays on v0.1)")
	tiersHeight := fs.Int64("names-tiers-height", 0, "first-tier name activation height (default: same as v0.2; -1: omit)")
	v2demo := fs.Bool("names-v2-demo", false, "short names v0.2 windows for local demos (blocks): term 3600, renew 600, grace 300, release 300, commit 10..300, recovery delay 30, confirm 10")
	fs.Parse(args)
	gen := map[string]uint64{}
	for _, kv := range strings.Split(*alloc, ",") {
		if kv == "" {
			continue
		}
		name, coins, _ := strings.Cut(kv, "=")
		var c uint64
		fmt.Sscan(coins, &c)
		a, err := agent.WalletAddress(name)
		if err != nil {
			fail(err)
		}
		gen[a.String()] = c * chain.Coin
	}
	for _, kv := range strings.Split(*allocAddr, ",") {
		if kv == "" {
			continue
		}
		addr, coins, _ := strings.Cut(kv, "=")
		var c uint64
		fmt.Sscan(coins, &c)
		var a chain.Address
		if err := a.UnmarshalJSON([]byte(`"` + addr + `"`)); err != nil {
			fail(err)
		}
		gen[a.String()] += c * chain.Coin
	}
	// Initial target: ~1/24 of hashes pass, tuned for ~1 s blocks at e=15 on one core; ASERT corrects.
	p := chain.Params{ChainID: "srn-localnet-1", PoW: chain.PoWParams{EdgeBits: *edge, CycleLen: *cyc}, TargetSpacing: *spacing, ASERTHalfLife: defaultHalfLife(*spacing, *halflife),
		InitialTarget: "0aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", BurnBps: 300, IssueBps: 100, FloorPPM: 20000,
		BlocksPerYear: 525_600, DeltaSafe: 0, MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, BaseFeeV2Height: 1, MaxCheckDepth: 1 << 16,
		Genesis: gen, GenesisTime: time.Now().UnixMilli()}
	if *v2h >= 0 {
		h := uint64(*v2h)
		p.NamesV2Height = &h
	}
	if *tiersHeight < -1 {
		fail(fmt.Errorf("-names-tiers-height must be -1 or nonnegative"))
	}
	p.NamesTiersHeight = p.NamesV2Height
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "names-tiers-height" {
			p.NamesTiersHeight = nil
			if *tiersHeight >= 0 {
				h := uint64(*tiersHeight)
				p.NamesTiersHeight = &h
			}
		}
	})
	if *v2demo {
		p.NamesV2 = &chain.NameParamsV2{Term: 3600, RenewWindow: 600, Grace: 300, MaxTerms: chain.NameMaxTermsV2, Release: 300,
			PremiumMult: chain.NamePremiumMultiplier, CommitMin: 10, CommitMax: 300, RecoveryDelay: 30, Confirm: 10}
	}
	if err := p.Validate(); err != nil {
		fail(err)
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		fail(err)
	}
}

func runNode(role string, args []string) {
	fs := flag.NewFlagSet(role, flag.ExitOnError)
	var c agent.Config
	c.Role = role
	fs.StringVar(&c.Name, "name", role, "")
	fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory")
	fs.StringVar(&c.Listen, "listen", "127.0.0.1:0", "listen address (use 0.0.0.0:PORT on a public host)")
	fs.StringVar(&c.Advertise, "advertise", "", "public host:port to put in our card (default: the listen address)")
	fs.Int64Var(&c.DHTCacheBytes, "dht-cache-bytes", 0, "replica cache byte limit including temporary writes (default 256 MiB)")
	fs.StringVar(&c.DataDir, "data", "", "data directory (blocks, payee tokens); empty = memory only")
	fs.BoolVar(&c.Mine, "mine", true, "chain role: mine blocks")
	fs.BoolVar(&c.NAT, "nat", false, "agent or web: be reachable through a relay without an inbound listener")
	if role == "agent" || role == "web" {
		fs.BoolVar(&c.AllowPrivateRelays, "allow-private-relays", false, "NAT host: allow local or private relay addresses")
	}
	if role == "relay" {
		l := relay.DefaultWebLimits()
		c.FreeWeb = &l
		fs.IntVar(&l.PerSite, "web-per-site", l.PerSite, "concurrent free web circuits per site")
		fs.IntVar(&l.Total, "web-circuits", l.Total, "concurrent free web circuits in total (0 disables)")
		fs.Int64Var(&l.SiteHourly, "web-site-hourly-bytes", l.SiteHourly, "free web bytes per rolling hour per site")
		fs.Int64Var(&l.GlobalHourly, "web-hourly-bytes", l.GlobalHourly, "free web bytes per rolling hour across all sites")
		fs.DurationVar(&l.Idle, "web-idle", l.Idle, "free web circuit idle timeout")
		fs.Int64Var(&l.Bytes, "web-bytes", l.Bytes, "total bytes per free web circuit, both directions")
		fs.Int64Var(&l.Rate, "web-rate", l.Rate, "bytes per second per free web circuit, both directions")
	}
	fs.StringVar(&c.WebDir, "dir", "", "web: serve files from this directory")
	fs.StringVar(&c.WebUpstream, "upstream", "", "web: forward HTTP to this TCP address (e.g. 127.0.0.1:8080)")
	fs.DurationVar(&c.MineFor, "mine-for", 0, "chain role: stop mining after this duration (node keeps running)")
	mineDuty := fs.Float64("mine-duty", 1, "chain role: fraction of time spent mining, 0 < d <= 1 (e.g. 0.25 on a small burstable VM)")
	paramsDefault := "params.json"
	if role == "web" {
		paramsDefault = ""
	}
	fs.StringVar(&c.ParamsPath, "params", paramsDefault, "chain parameters file")
	fs.StringVar(&c.LogPath, "log", role+".log", "")
	fs.StringVar(&c.ChainDump, "dump", "chain.json", "")
	fs.StringVar(&c.SeedName, "seed-name", "chain", "bootstrap node name (its public info must be in -keys)")
	fs.StringVar(&c.SeedID, "seed-id", "", "bootstrap node root id (hex, from its .pub.json); preferred on the Internet")
	fs.StringVar(&c.SeedEndpoint, "seed", "", "bootstrap endpoint")
	fs.StringVar(&c.Brain, "brain", "stub", "")
	fs.StringVar(&c.Model, "model", "", "")
	fs.StringVar(&c.Task, "task", "", "client topic (client mode)")
	fs.StringVar(&c.Target, "target", "", "client: root id (hex, from `srn id`) of the agent to call; default: the first one found")
	fs.StringVar(&c.Capability, "capability", "qa.answer", "")
	fs.IntVar(&c.Questions, "questions", 3, "")
	fs.Uint64Var(&c.PricePerKiB, "price", 20, "relay price, base units per KiB")
	ready := fs.String("ready", "", "write the endpoint here when listening")
	fs.Parse(args)
	if !(*mineDuty > 0 && *mineDuty <= 1) {
		fail(fmt.Errorf("-mine-duty must be in (0, 1], got %v", *mineDuty))
	}
	node.MineDuty = *mineDuty

	n, err := agent.Start(c)
	if err != nil {
		fail(err)
	}
	if *ready != "" {
		os.WriteFile(*ready, []byte(n.Identity().Card.Endpoint), 0o644)
	}
	var stop atomic.Bool
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; stop.Store(true); n.StopNetwork() }()

	switch role {
	case "chain":
		err = agent.RunChainNode(n, &stop)
	default:
		if err = n.JoinNetwork(); err != nil {
			break
		}
		if role == "web" {
			err = agent.RunWeb(n, &stop) // a website needs no wallet or chain session
		} else {
			if err = n.WaitForChain(); err != nil {
				break
			}
			go n.RecoverClaims(role)
			if role == "relay" {
				err = agent.RunRelay(n)
			} else if c.Task != "" {
				err = agent.RunClientAgent(n)
			} else {
				err = agent.RunServerAgent(n)
			}
		}
	}
	n.CloseWithResult(err)
	if err != nil {
		fail(err)
	}
}

// spvOpts are the name-verification flags of fetch, proxy and name resolve.
type spvOpts struct {
	params, validator, sources, stateDir *string
	rateWindow                           *time.Duration
}

func spvFlags(fs *flag.FlagSet) *spvOpts {
	home, _ := os.UserHomeDir()
	return &spvOpts{
		params:     fs.String("names-params", "", "params.json of the chain: with names v0.2, verify names against a PoW header chain (SPV) instead of trusting the pinned node"),
		validator:  fs.String("validator", "", "SPV (required with -names-params): a second full validator host:port@<root id hex>, administered separately from the pinned node; both must report the same current tip"),
		sources:    fs.String("header-source", "", "extra header sources host:port@<root id hex>,... (headers only, no vote on the tip; role:chain DHT nodes are added)"),
		stateDir:   fs.String("state-dir", filepath.Join(home, ".srn", "names"), "persisted name seq high-water marks and header anchors"),
		rateWindow: fs.Duration("rate-window", chain.DefaultRateWindow, "SPV chainwork-rate check (defence in depth): minimum age of the trusted checkpoint it measures from; fails closed until one is this old"),
	}
}

func (o *spvOpts) connect(seedAddr, seedID, chainAddr, chainID string) (*agent.Net, error) {
	co := agent.ConnectOptions{SeedAddr: seedAddr, SeedID: seedID, ChainAddr: chainAddr, ChainID: chainID, StateDir: *o.stateDir, Validator: *o.validator}
	if *o.sources != "" {
		co.HeaderSources = strings.Split(*o.sources, ",")
	}
	if *o.params != "" {
		p, err := agent.LoadParams(*o.params)
		if err != nil {
			return nil, err
		}
		co.Params = p
	}
	n, err := agent.ConnectWith(co)
	if err == nil && n.Light != nil {
		n.Light.RateWindow = *o.rateWindow
	}
	return n, err
}

func pqcKeyID(f *agent.DelegationFile) string {
	id := pqc.KeyID(f.Delegation.KeySuite, f.Delegation.KeyPub)
	return fmt.Sprintf("%x", id[:8])
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "srn:", err)
	os.Exit(1)
}

// nameCmd runs `srn name <op>` (SRN Names v0.1, prototype/NAMES-CONTRACT.md).
func nameCmd(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, `usage: srn name <op> [flags]   (each op: -h for its flags)
names v0.2 chains (use <label>.<tier>, e.g. base.agent, for registrations from names_tiers_height):
  commit     -from n1 -name base.agent -recovery r1,r2  commitment; policy {K_cur = n1, H(r1), H(r2)} (kept in -keys)
  reveal     -from n1 -name base.agent                  register (burns the rent, plus the premium after a release)
  renew      -from n1 -name base.agent                  in the last renew-window blocks of the term, or in grace
  min-seq    -from n1 -name base.agent -min-seq N       records need seq >= N (this epoch)
  policy     -from payer -name base.agent -action transfer|recover -auth n1,r1 -new-owner n2 [-new-recovery r3,r4]
             2 of 3 policy keys; cold pair (r1,r2) acts at once, a pair with K_cur waits the recovery delay
  cancel     -from payer -name base.agent -auth r1,r2   the cold pair cancels a pending action
  delegate   -from n1 -name base.agent -out rk.json [-days 30]   K_cur certifies a fresh record key
  publish    -delegation rk.json -name base.agent[,blog.base.agent] -server <id|node> [-endpoint ...] [-refresh 30m] [-once]
             signs 1-hour records and re-signs them every -refresh while it runs
names v0.1 chains:
  commit     -from n1 -name alice                 commitment (salt kept in -keys)
  reveal     -from n1 -name alice [-key-from n1]  register; record key = wallet key of -key-from
  renew      -from n1 -name alice                 pay one more term
  transfer   -from n1 -name alice -to <address> [-key-from n2]
  update-key -from n1 -name alice -key-from n2    new record key (invalidates old records)
both:
  set-record -key-from n1 -name alice|notes.alice -server <id|node name> [-endpoint host:port,...]
  tier data for set-record/publish:
    .agent  -agent-card FILE (default: discover the target's signed card each round)
    .site   web.open is added automatically
    .box    -box-relay ID|NODE -box-id HEX -box-ek FILE
    .svc    -schemas HEX,... -price fixed=N,per_chunk=N,per_kib=N,max_total=N
  resolve    [-validator host:port@id] [-header-source host:port@id,...] [-state-dir DIR] alice   verified name -> server id (or use -name alice)
             (SPV with -params of a names v0.2 chain: the pinned -node and -validator must agree on the tip)
common: -keys DIR -node host:port -node-id hex -params params.json [-wait=true]
set-record/resolve/publish: -seed/-seed-id (default: -node/-node-id)`)
		os.Exit(2)
	}
	op := args[0]
	fs := flag.NewFlagSet("name "+op, flag.ExitOnError)
	fs.StringVar(&agent.KeysDir, "keys", "keys", "key directory")
	from := fs.String("from", "", "owner node name (its wallet signs and pays)")
	keyFrom := fs.String("key-from", "", "node whose wallet key is the record key (default: -from)")
	name := fs.String("name", "", "SRN name")
	to := fs.String("to", "", "transfer: new owner address (hex)")
	nodeAddr := fs.String("node", "", "chain node host:port")
	nodeID := fs.String("node-id", "", "chain node root id (hex)")
	seedAddr := fs.String("seed", "", "DHT seed host:port (default: -node)")
	seedID := fs.String("seed-id", "", "DHT seed root id (default: -node-id)")
	paramsPath := fs.String("params", "params.json", "")
	wait := fs.Bool("wait", true, "wait for confirmations")
	server := fs.String("server", "", "set-record: server id (64 hex / 52 base32) or node name in -keys")
	endpoints := fs.String("endpoint", "", "set-record: comma-separated host:port hints")
	mailbox := fs.String("mailbox", "", "set-record: optional mailbox")
	caps := fs.String("caps", "", "set-record: comma-separated capability ids")
	schemas := fs.String("schemas", "", "set-record: comma-separated schema ids")
	agentCard := fs.String("agent-card", "", ".agent: signed AgentCard JSON file (default: current DHT card)")
	boxRelay := fs.String("box-relay", "", ".box: mailbox relay id (64 hex) or node name in -keys")
	boxID := fs.String("box-id", "", ".box: 16-byte mailbox id (32 hex)")
	boxEK := fs.String("box-ek", "", ".box: raw 1568-byte ML-KEM-1024 encapsulation key file")
	price := fs.String("price", "", ".svc: fixed=N,per_chunk=N,per_kib=N,max_total=N in SRN base units")
	seq := fs.Uint64("seq", 0, "set-record: sequence number (default: unix nanoseconds)")
	ttl := fs.Duration("ttl", 7*24*time.Hour, "set-record: record lifetime (v0.1: max 30 days; v0.2: max 1 h)")
	recovery := fs.String("recovery", "", "v0.2 commit: two node names whose wallet keys are the recovery keys")
	minSeq := fs.Uint64("min-seq", 0, "min-seq: new minimum record seq")
	action := fs.String("action", "recover", "policy: transfer | recover")
	auth := fs.String("auth", "", "policy/cancel: node names whose wallet keys sign (2 of the policy's 3)")
	newOwner := fs.String("new-owner", "", "policy: node whose wallet key becomes K_cur (signs the new policy; default -from)")
	newRec := fs.String("new-recovery", "", "policy: two new recovery-key node names (default: keep)")
	out := fs.String("out", "", "delegate: output file")
	days := fs.Int("days", 30, "delegate: certificate lifetime in days (max 30)")
	delegation := fs.String("delegation", "", "publish: delegation file from `srn name delegate`")
	refresh := fs.Duration("refresh", 30*time.Minute, "publish: re-sign interval")
	lifetime := fs.Duration("lifetime", time.Hour, "publish: record lifetime (max 1 h)")
	once := fs.Bool("once", false, "publish: publish once and exit")
	spv := spvFlags(fs)
	flags := args[1:]
	var positional string
	if op == "resolve" && len(flags) > 0 && !strings.HasPrefix(flags[0], "-") {
		positional, flags = flags[0], flags[1:]
	}
	fs.Parse(flags)
	if *keyFrom == "" {
		*keyFrom = *from
	}
	if *seedAddr == "" {
		*seedAddr, *seedID = *nodeAddr, *nodeID
	}
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, ",")
	}
	if op == "resolve" {
		if fs.NArg() == 1 && positional == "" {
			positional = fs.Arg(0)
		} else if fs.NArg() != 0 {
			fail(errors.New("resolve accepts one name"))
		}
		if positional != "" {
			if *name != "" {
				fail(errors.New("give the name once, positionally or with -name"))
			}
			*name = positional
		}
		if *name == "" {
			fail(errors.New("missing -name"))
		}
		if err := names.Valid(*name); err != nil {
			fail(err)
		}
		if _, err := os.Stat(*paramsPath); err == nil && *spv.params == "" {
			*spv.params = *paramsPath
		}
		cn, err := spv.connect(*seedAddr, *seedID, *nodeAddr, *nodeID)
		if err != nil {
			fail(err)
		}
		if cn.Names == nil {
			fail(fmt.Errorf("resolve needs -node/-node-id or -seed/-seed-id"))
		}
		res, err := cn.Names.Resolve(*name)
		if err != nil {
			fail(err)
		}
		b, _ := json.MarshalIndent(map[string]any{"name": res.Name, "server": web.HostID(res.ServerID), "server_hex": res.ServerID.String(),
			"endpoints": res.Endpoints, "seq": res.Seq, "verified": res.Verified, "url": "srn://" + res.Name + "/", "mode": cn.NameMode(),
			"tier": res.Tier, "urn": res.URN, "pending_change": res.Pending}, "", "  ")
		fmt.Println(string(b))
		return
	}
	p, err := agent.LoadParams(*paramsPath)
	if err != nil {
		fail(err)
	}
	var txid string
	v2 := p.NamesV2Height != nil
	if *newOwner == "" {
		*newOwner = *from
	}
	var spec agent.RecordSpec
	if op == "set-record" || op == "publish" {
		spec = agent.RecordSpec{Name: *name, Server: *server, Endpoints: split(*endpoints), Mailbox: *mailbox, Caps: split(*caps), Schemas: split(*schemas)}
		if err := applyTierFlags(&spec, *agentCard, *boxRelay, *boxID, *boxEK, *price); err != nil {
			fail(err)
		}
	}
	switch op {
	case "commit":
		var c chain.Hash
		if v2 {
			txid, c, err = agent.NameCommitV2(p, *from, *nodeAddr, *nodeID, *name, split(*recovery), *wait)
		} else {
			txid, c, err = agent.NameCommit(p, *from, *nodeAddr, *nodeID, *name, *wait)
		}
		if err == nil {
			fmt.Println("commitment", c)
		}
	case "reveal":
		if v2 {
			txid, err = agent.NameRevealV2(p, *from, *nodeAddr, *nodeID, *name, *wait)
		} else {
			txid, err = agent.NameReveal(p, *from, *keyFrom, *nodeAddr, *nodeID, *name, *wait)
		}
	case "min-seq":
		txid, err = agent.NameMinSeq(p, *from, *nodeAddr, *nodeID, *name, *minSeq, *wait)
	case "policy":
		txid, err = agent.NamePolicyChange(p, *from, *nodeAddr, *nodeID, *name, *action, split(*auth), *newOwner, split(*newRec), *wait)
	case "cancel":
		txid, err = agent.NameCancel(p, *from, *nodeAddr, *nodeID, *name, split(*auth), *wait)
	case "delegate":
		if *out == "" {
			fail(fmt.Errorf("delegate needs -out"))
		}
		f, err := agent.Delegate(p, *from, *nodeAddr, *nodeID, *name, *out, time.Duration(*days)*24*time.Hour)
		if err != nil {
			fail(err)
		}
		fmt.Printf("delegation for %s epoch=%d record key %s valid until %d -> %s\n", f.Delegation.Name, f.Delegation.Epoch,
			pqcKeyID(f), f.Delegation.Expiry, *out)
		return
	case "publish":
		b, err := os.ReadFile(*delegation)
		if err != nil {
			fail(err)
		}
		var f agent.DelegationFile
		if err := json.Unmarshal(b, &f); err != nil || f.Delegation == nil {
			fail(fmt.Errorf("bad delegation file %s: %v", *delegation, err))
		}
		var specs []agent.RecordSpec
		for _, nm := range strings.Split(*name, ",") {
			spec.Name = nm
			specs = append(specs, spec)
		}
		var stop atomic.Bool
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		go func() { <-sig; stop.Store(true) }()
		err = agent.Publish(agent.PublishOptions{Delegation: &f, Specs: specs, SeedAddr: *seedAddr, SeedID: *seedID, ChainAddr: *nodeAddr, ChainID: *nodeID,
			Refresh: *refresh, Lifetime: *lifetime, Once: *once, Log: func(s string) { fmt.Println(time.Now().Format("15:04:05"), s) }}, &stop)
		if err != nil {
			fail(err)
		}
		return
	case "renew":
		txid, err = agent.NameRenew(p, *from, *nodeAddr, *nodeID, *name, *wait)
	case "transfer":
		kf := ""
		if *keyFrom != *from {
			kf = *keyFrom
		}
		txid, err = agent.NameTransfer(p, *from, *nodeAddr, *nodeID, *name, *to, kf, *wait)
	case "update-key":
		txid, err = agent.NameUpdateKey(p, *from, *keyFrom, *nodeAddr, *nodeID, *name, *wait)
	case "set-record":
		spec.Seq, spec.TTL = *seq, *ttl
		r, stored, err := agent.SetRecord(p, *keyFrom, *nodeAddr, *nodeID, *seedAddr, *seedID, spec)
		if err != nil {
			fail(err)
		}
		fmt.Printf("record %s -> %s seq=%d epoch=%d stored at %d DHT nodes\n", r.Name, r.ServerID, r.Seq, r.Epoch, stored)
		return
	default:
		fail(fmt.Errorf("unknown name op %q", op))
	}
	if txid != "" {
		fmt.Println("txid", txid)
	}
	if err != nil {
		fail(err)
	}
}

// defaultHalfLife keeps the existing 20 s half-life for the fast local and
// test chains (spacing <= 1 s) and otherwise uses 30 x spacing, which keeps the
// ASERT mean-interval gain ln2*spacing/halflife well inside (0, 2) (Astra A8 PoW
// recommends 120 s blocks with a 1 h half-life for 1-20 miners).
func defaultHalfLife(spacing, explicit int64) int64 {
	if explicit > 0 {
		return explicit
	}
	if spacing <= 1000 {
		return 20_000
	}
	return 30 * spacing
}

// gatewayCmd runs `srn gateway`: an HTTP JSON API (plain HTTP, no
// TLS) for the web wallet, in front of one chain node pinned by its root id.
func gatewayCmd(args []string) {
	fs := flag.NewFlagSet("gateway", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8090", "local address; plain HTTP, so keep it on loopback behind a TLS front")
	anyAddr := fs.Bool("allow-nonloopback", false, "allow a -listen address that is not loopback (plain HTTP on a network)")
	seedAddr := fs.String("seed", "", "chain node host:port (also the DHT seed for names)")
	seedID := fs.String("seed-id", "", "that node's root id (hex)")
	origins := fs.String("allow-origin", "http://127.0.0.1:8000,http://localhost:8000", "comma-separated browser origins allowed by CORS (\"*\" = any)")
	rate := fs.Int("rate", 120, "requests per minute per client IP")
	burst := fs.Int("burst", 30, "rate-limit bucket size")
	ipHeader := fs.String("client-ip-header", "", "header with the real client IP, trusted only from loopback peers (e.g. CF-Connecting-IP behind cloudflared)")
	maxConns := fs.Int("max-conns", 256, "concurrent connections")
	paramsPath := fs.String("params", "", "the chain's params.json: enables /v1/supply (replays the node's blocks, checking each state root)")
	fs.Parse(args)
	if *seedAddr == "" || *seedID == "" {
		fail(fmt.Errorf("gateway needs -seed and -seed-id"))
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		fail(err)
	}
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && host != "localhost" && !*anyAddr {
		fail(fmt.Errorf("-listen %s is not loopback; the gateway speaks plain HTTP (add -allow-nonloopback to override)", *listen))
	}
	var allow []string
	for _, o := range strings.Split(*origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			allow = append(allow, strings.TrimSuffix(o, "/"))
		}
	}
	be := &gateway.SRN{Addr: *seedAddr, ID: *seedID}
	if err := be.Start(); err != nil {
		fail(err)
	}
	var backend gateway.Backend = be
	if *paramsPath != "" {
		p, err := agent.LoadParams(*paramsPath)
		if err != nil {
			fail(err)
		}
		ws, err := gateway.NewSupply(be, p)
		if err != nil {
			fail(err)
		}
		backend = ws
		go ws.Supply() // first replay in the background
		go ws.Cards()  // first directory lookup for /v1/network
	}
	srv := gateway.New(gateway.Config{Backend: backend, AllowOrigins: allow, RatePerMin: *rate, Burst: *burst, ClientIPHeader: *ipHeader,
		Submit:   (&gateway.SRN{Addr: *seedAddr, ID: *seedID}).Submit,
		MaxConns: *maxConns, Node: *seedAddr, NodeID: *seedID,
		Log: func(ev string, m map[string]any) {
			if ev != "gateway_request" {
				b, _ := json.Marshal(m)
				fmt.Fprintf(os.Stderr, "%s %s %s\n", time.Now().Format("15:04:05"), ev, b)
			}
		}})
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fail(err)
	}
	fmt.Printf("SRN gateway (chain reads and signed transfers, plain HTTP) on http://%s  chain node %s@%s  CORS %v\n", ln.Addr(), *seedAddr, (*seedID)[:min(16, len(*seedID))], allow)
	fail(srv.Serve(ln))
}

func applyTierFlags(spec *agent.RecordSpec, cardPath, relay, boxID, ekPath, price string) error {
	if cardPath != "" {
		b, err := os.ReadFile(cardPath)
		if err != nil {
			return err
		}
		spec.AgentCard = new(ident.AgentCard)
		if err := json.Unmarshal(b, spec.AgentCard); err != nil {
			return fmt.Errorf("-agent-card: %w", err)
		}
	}
	if relay != "" || boxID != "" || ekPath != "" {
		if relay == "" || boxID == "" || ekPath == "" {
			return fmt.Errorf(".box needs -box-relay, -box-id and -box-ek together")
		}
		id, err := ident.ParseID(relay)
		if err != nil {
			id, err = agent.RootID(relay)
			if err != nil {
				return fmt.Errorf("-box-relay: %w", err)
			}
		}
		mailbox, err := hex.DecodeString(boxID)
		if err != nil || len(mailbox) != 16 {
			return fmt.Errorf("-box-id needs 32 hex digits")
		}
		ek, err := os.ReadFile(ekPath)
		if err != nil {
			return err
		}
		spec.Box = &names.BoxPointer{RelayID: id.String(), MailboxID: mailbox, EK: ek}
	}
	if price != "" {
		p := &names.Price{Currency: "srn"}
		fields := map[string]*uint64{"fixed": &p.Fixed, "per_chunk": &p.PerChunk, "per_kib": &p.PerKiB, "max_total": &p.MaxTotal}
		for _, field := range strings.Split(price, ",") {
			k, v, _ := strings.Cut(field, "=")
			n, err := strconv.ParseUint(v, 10, 64)
			dst := fields[k]
			if err != nil || dst == nil {
				return fmt.Errorf("-price: invalid or duplicate field %q", field)
			}
			*dst = n
			delete(fields, k)
		}
		if len(fields) != 0 {
			return fmt.Errorf("-price needs fixed, per_chunk, per_kib and max_total")
		}
		spec.Price = p
	}
	return nil
}
