package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/search"
	"srn/internal/web"
)

type srnBackend struct {
	seed, seedID, name, params, index string
	fetchURL                          func(context.Context, *web.URL) (*web.Response, error) // tests only; nil uses fetch
}

func (b *srnBackend) connect(ctx context.Context) (*agent.Net, error) {
	n, err := agent.ConnectContext(ctx, b.seed, b.seedID, "", "")
	if err != nil {
		return nil, errors.New("could not connect to the pinned SRN seed")
	}
	n.DHT.EndpointFilter = func(ep string) (string, error) {
		if ep == b.seed {
			return ep, nil
		}
		return web.PublicEndpointContext(ctx, ep)
	}
	return n, nil
}

func (b *srnBackend) fetch(ctx context.Context, u *web.URL) (*web.Response, error) {
	n, err := b.connect(ctx)
	if err != nil {
		return nil, err
	}
	resolve := func(id ident.ID) (string, error) { return n.ResolveIDContext(ctx, id) }
	resolveName := func(name string) (*names.Resolution, error) { return n.Names.ResolveContext(ctx, name) }
	r, err := web.FetchWithContext(ctx, n.Sess, u, resolve, resolveName, web.FetchOptions{Accept: "text/markdown, text/plain;q=0.9, text/html;q=0.5", PublicOnly: true, Timeout: time.Minute})
	if err != nil {
		return nil, errors.New("SRN fetch failed during name resolution, peer connection or response read")
	}
	return r, nil
}

func formatPage(u *web.URL, r *web.Response) string {
	_, sigErr := web.VerifyResponse(r)
	name := "(none)"
	if u.Name != "" && r.VerifiedName == u.Name {
		name = u.Name
	}
	body := r.Body
	format := ""
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t == "text/html" {
		body = []byte(web.ConvertHTML(body, u.String()).Markdown)
		format = " (HTML converted locally to Markdown)"
	}
	return fmt.Sprintf("status=%d verified_peer=%s verified_name=%s content_signature_verified=%t%s\n%s", r.Code, r.PeerID, name, sigErr == nil, format, untrusted(string(body)))
}

func (b *srnBackend) resolve(ctx context.Context, name string) (ident.ID, bool, error) {
	n, err := b.connect(ctx)
	if err != nil {
		return ident.ID{}, false, err
	}
	r, err := n.Names.ResolveContext(ctx, name)
	if err != nil || r.Name != name || !r.Verified || r.Fresh(time.Now()) != nil {
		return ident.ID{}, false, errors.New("verified=false: no current verified SRN record for this name")
	}
	return r.ServerID, true, nil
}

var searchSiteNames = []string{"search", "search.site"}

func (b *srnBackend) search(ctx context.Context, q string, limit int) (string, error) {
	type hit struct{ Title, URL, Snippet string }
	hits := []hit{}
	_, err := os.Stat(filepath.Join(b.index, "docs.json"))
	switch {
	case err == nil:
		ix, err := search.Load(b.index)
		if err != nil {
			return "", errors.New("could not read local SRN search index")
		}
		for _, h := range ix.Search(q, limit) {
			hits = append(hits, hit{h.Doc.Title, h.Doc.URL, h.Snippet})
		}
	case errors.Is(err, os.ErrNotExist):
		// The live testnet registers the search site as "search" (single-label
		// names); "search.site" is its name once two-label names are enabled.
		var body []byte
		for _, name := range searchSiteNames {
			u, _ := web.ParseURL("srn://" + name + "/search.json?q=" + url.QueryEscape(q))
			get := b.fetch
			if b.fetchURL != nil {
				get = b.fetchURL
			}
			if r, err := get(ctx, u); err == nil && r.Code == 200 && r.VerifiedName == name {
				body = r.Body
				break
			}
		}
		if body == nil {
			return "", errors.New("no SRN search index reachable (local -index, srn://search/ or srn://search.site/)")
		}
		var page struct{ Results *[]hit }
		if json.Unmarshal(body, &page) != nil || page.Results == nil {
			return "", errors.New("the search site returned an invalid index response")
		}
		hits = (*page.Results)[:min(limit, len(*page.Results))]
	default:
		return "", errors.New("could not access local SRN search index")
	}
	if len(hits) == 0 {
		return "No matching pages.", nil
	}
	var out strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&out, "%s\n%s\n%s\n\n", h.Title, h.URL, h.Snippet)
	}
	return strings.TrimSpace(out.String()), nil
}

func (b *srnBackend) balance() (chain.Address, uint64, error) {
	addr, err := agent.WalletAddress(b.name)
	if err != nil {
		return addr, 0, errors.New("wallet public address unavailable (check -keys and -name)")
	}
	_, _, bal, err := agent.QueryStatus("", b.seedID, b.seed, addr.String())
	if err != nil {
		return addr, 0, errors.New("could not read wallet balance from pinned chain node")
	}
	return addr, bal, nil
}

// Open the wallet RPC only for an explicit paid call. Reads use ephemeral
// identities. Pay through the same pinned chain node used by status/resolve.
func (b *srnBackend) payer(limit *paymentLimit) (*agent.Node, func(), error) {
	ctx := limit.ctx
	params, err := agent.LoadParams(b.params)
	if err != nil || params.ChainID == "" {
		return nil, nil, errors.New("invalid wallet chain parameters (check -params)")
	}
	keys, err := agent.DeriveKeys(b.name)
	if err != nil {
		return nil, nil, errors.New("wallet keys unavailable (check -keys and -name)")
	}
	n, err := b.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	id, _ := ident.ParseID(b.seedID)
	tc, err := netx.DialContext(ctx, b.seed, n.Sess, &id, nil, agent.WalletCallTimeout)
	if err != nil {
		return nil, nil, errors.New("could not connect wallet to pinned chain node")
	}
	w := node.NewWallet(keys.Wallet, &netx.Client{C: tc, Timeout: agent.WalletCallTimeout}, params.ChainID)
	addr, err := agent.WalletAddress(b.name)
	if err != nil || addr != w.Addr {
		tc.Close()
		return nil, nil, errJournal
	}
	mcpPath := receiptPath(agent.KeysDir, "mcp", w.Chain, w.Addr)
	w.Authorize = func(tx *chain.Tx) error {
		if err := checkWalletNonce(agent.KeysDir, w.Chain, w.Addr, tx.Nonce, ""); err != nil {
			return err
		}
		return limit.authorize(tx)
	}
	w.ReleaseRejected = limit.release
	record := func(tx *chain.Tx, status string) error {
		r := walletReceipt{Signed: tx, TxID: tx.ID(), To: tx.To, Amount: coins(tx.Amount), Nonce: tx.Nonce}
		if tx.Type == chain.TxChannelRefund {
			r.RefundOpening = limit.refundOpening
		}
		if e := limit.server.activeEntry; e != nil {
			r.JournalKey = filepath.Base(limit.server.journal.path(e.Key))
		}
		return r.save(mcpPath, status)
	}
	w.BeforeSubmit = func(tx *chain.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := record(tx, unacknowledged); err != nil {
			return err
		}
		if err := limit.beforeSubmit(tx); err != nil {
			// The process is still here and knows it never submitted this signature.
			if e := record(tx, refused); e != nil {
				return e
			}
			return err
		}
		return nil
	}
	w.RecordRejected = func(tx *chain.Tx) error {
		if err := record(tx, refused); err != nil {
			return err
		}
		return limit.rejected(tx)
	}
	w.Submitted = func(tx *chain.Tx) error {
		if err := record(tx, accepted); err != nil {
			return err
		}
		return limit.submitted(tx)
	}
	w.FeeCap = limit.feeLimit
	brain, _ := agent.NewBrain("stub", "")
	payer := &agent.Node{Cfg: agent.Config{Name: b.name, Capability: "qa.answer"}, Brain: brain, Keys: keys, DHT: n.DHT, Wallet: w, Params: params}
	return payer, func() { tc.Close() }, nil
}

func (b *srnBackend) send(to chain.Address, amount uint64, limit *paymentLimit) (chain.Hash, error) {
	p, close, err := b.payer(limit)
	if err != nil {
		return chain.Hash{}, err
	}
	defer close()
	tx := &chain.Tx{Type: chain.TxTransfer, To: &to, Amount: amount}
	return p.Wallet.Send(tx)
}

func (b *srnBackend) ask(id ident.ID, question string, relay uint64, limit *paymentLimit) (string, uint64, error) {
	p, close, err := b.payer(limit)
	if err != nil {
		return "", 0, err
	}
	defer close()
	p.Cfg.Target = id.String()
	q := agent.SingleQuestion{Context: limit.ctx, Question: question, RelayDeposit: relay,
		SetOpeningFee: func(deposit uint64) { p.Wallet.FeeCap = limit.openingFee(deposit) },
	}
	if err := q.Ask(p); err != nil {
		return "", q.Paid, err
	}
	return q.Answer, q.Paid, nil
}

func (b *srnBackend) refund(id chain.Hash, limit *paymentLimit) (chain.Hash, error) {
	limit.refundOpening = &id
	n, close, err := b.payer(limit)
	if err != nil {
		return chain.Hash{}, err
	}
	defer close()
	path := receiptPath(agent.KeysDir, "mcp", n.Wallet.Chain, n.Wallet.Addr)
	r, err := readReceipt(path)
	if err != nil {
		return chain.Hash{}, err
	}
	if r != nil && r.Status == unacknowledged && r.RefundOpening != nil && *r.RefundOpening == id && r.Signed != nil && r.Signed.Type == chain.TxChannelRefund {
		if limit.refundFee != 0 && limit.refundFee < r.Signed.MaxFee {
			return chain.Hash{}, agent.ErrRefundFee
		}
		limit.fees = r.Signed.MaxFee
		return r.TxID, submitRecorded(n.Wallet, r, path)
	}
	return n.RefundWithFee(id, limit.refundFee)
}

func (b *srnBackend) paymentJournal() *paymentJournal {
	dir := agent.KeysDir
	// Read-only tools can start before a wallet has been configured.
	params, paramsErr := agent.LoadParams(b.params)
	addr, addrErr := agent.WalletAddress(b.name)
	var network, scope string
	if paramsErr == nil && addrErr == nil {
		network = params.ChainID
		scope = walletScope(network, addr)
	}
	return &paymentJournal{dir: dir, name: scope, network: network, address: &addr, seedID: b.seedID, status: b.included, scope: b.walletScope, replay: b.replay, receipt: func() (string, error) {
		return filepath.Join(dir, scope+".mcp.json"), nil
	}}
}

func (b *srnBackend) walletScope() (string, error) {
	p, err := agent.LoadParams(b.params)
	if err != nil {
		return "", errJournal
	}
	addr, err := agent.WalletAddress(b.name)
	if err != nil {
		return "", errJournal
	}
	return walletScope(p.ChainID, addr), nil
}
func (b *srnBackend) replay(ctx context.Context, tx *chain.Tx) error {
	scope, err := b.walletScope()
	if err != nil || scope != walletScope(tx.ChainID, tx.From) {
		return errJournal
	}
	n, err := b.connect(ctx)
	if err != nil {
		return err
	}
	peer, err := ident.ParseID(b.seedID)
	if err != nil {
		return err
	}
	c, err := netx.DialContext(ctx, b.seed, n.Sess, &peer, nil, agent.WalletCallTimeout)
	if err != nil {
		return err
	}
	defer c.Close()
	path := receiptPath(agent.KeysDir, "mcp", tx.ChainID, tx.From)
	receipt, err := readReceipt(path)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.TxID != tx.ID() || receipt.Signed == nil || !bytes.Equal(receipt.Signed.Sig, tx.Sig) {
		return errJournal
	}
	w := node.Wallet{Chain: tx.ChainID, Addr: tx.From, RPC: &netx.Client{C: c, Timeout: agent.WalletCallTimeout}}
	return submitRecorded(&w, receipt, path)
}

func submitRecorded(wallet *node.Wallet, r *walletReceipt, path string) error {
	w := node.Wallet{Chain: wallet.Chain, Addr: wallet.Addr, RPC: wallet.RPC}
	_, err := w.SubmitSigned(r.Signed)
	status := submissionStatus(err)
	if status != unacknowledged {
		if saveErr := r.save(path, status); saveErr != nil {
			return saveErr
		}
	}
	return err
}

func (b *srnBackend) included(ctx context.Context, id chain.Hash) (bool, error) {
	n, err := b.connect(ctx)
	if err != nil {
		return false, err
	}
	peer, err := ident.ParseID(b.seedID)
	if err != nil {
		return false, err
	}
	c, err := netx.DialContext(ctx, b.seed, n.Sess, &peer, nil, agent.WalletCallTimeout)
	if err != nil {
		return false, err
	}
	defer c.Close()
	var st node.TxStatus
	err = (&netx.Client{C: c, Timeout: agent.WalletCallTimeout}).Call("chain.tx_status", id, &st)
	return st.Included, err
}

func (b *srnBackend) openings(ctx context.Context, after string) (agent.OpeningPage, error) {
	page, err := agent.RecordedOpenings(b.name, after)
	if err != nil || len(page.Openings) == 0 {
		return page, err
	}
	n, close, err := b.payer(&paymentLimit{ctx: ctx})
	if err != nil {
		return page, err
	}
	defer close()
	err = n.CheckOpenings(&page)
	return page, err
}
func reportOpenings(ctx context.Context, b *srnBackend, out io.Writer, onlyRefundable bool) error {
	after := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := b.openings(ctx, after)
		if err != nil {
			return errors.New("opening status unavailable")
		}
		if len(page.Openings) == 0 && after == "" && !onlyRefundable {
			_, err = fmt.Fprintln(out, "No recorded openings.")
			return err
		}
		for _, o := range page.Openings {
			if !onlyRefundable || o.Status == "refundable" {
				if err := json.NewEncoder(out).Encode(o); err != nil {
					return err
				}
			}
		}
		if page.Next == "" {
			return nil
		}
		after = page.Next
	}
}
