// Package verify is the third-party verifier for a demo run. It trusts
// nothing but the files: it re-verifies every log signature and hash link,
// replays the chain from genesis (PoW, every hybrid signature, state roots),
// and cross-checks the six success-criterion steps across independent logs.
package verify

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/evlog"
	"srn/internal/ident"
	"srn/internal/pay"
	"srn/internal/pqc"
)

type report struct {
	w      io.Writer
	failed int
	passed int
	// complete is set only after every mandatory stage ran. An early return
	// (missing evidence) can never print VERIFIED, even with no failed check
	// recorded so far (A7 High 5).
	complete bool
}

func (r *report) check(name string, ok bool, detail string, args ...any) bool {
	st := "PASS"
	if !ok {
		st = "FAIL"
		r.failed++
	} else {
		r.passed++
	}
	fmt.Fprintf(r.w, "  [%s] %-44s %s\n", st, name, fmt.Sprintf(detail, args...))
	return ok
}

type actor struct {
	log    *evlog.Verified
	role   string
	wallet chain.Address
	card   *ident.AgentCard
	id     ident.ID
}

func data[T any](e evlog.Event) T {
	var v T
	json.Unmarshal(e.Data, &v)
	return v
}

func first(v *evlog.Verified, typ string) (evlog.Event, bool) {
	ev := v.Find(typ)
	if len(ev) == 0 {
		return evlog.Event{}, false
	}
	return ev[0], true
}

func evTime(e evlog.Event) uint64 {
	t, _ := time.Parse(time.RFC3339Nano, e.Time)
	return uint64(t.Unix())
}

// Run verifies dir and writes a report; returns overall success.
func Run(dir string, w io.Writer) bool {
	r := &report{w: w}
	pol := pqc.DefaultPolicy()
	fmt.Fprintf(w, "SRN third-party verification of %s\n\n1. Logs (signature + hash chain of every event)\n", dir)
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	sort.Strings(files)
	if len(files) == 0 {
		fmt.Fprintln(w, "  no audit logs found; drop counts unavailable")
	}
	actors := map[string]*actor{}
	for _, f := range files {
		v, err := evlog.ReadRetained(f, pol)
		if !r.check("log "+filepath.Base(f), err == nil, "%s", errOr(err, func() string {
			return fmt.Sprintf("%d events, author %s, root %s", len(v.Events), v.Cert.ID().Short(), pqc.SuiteName(v.Cert.RootSuite))
		})) {
			continue
		}
		for _, e := range v.Find("audit_observations_dropped") {
			var counts struct {
				Count      uint64
				Required   uint64
				Truncated  uint64
				LowDisk    uint64            `json:"low_disk"`
				WriteError uint64            `json:"write_error"`
				ByType     map[string]uint64 `json:"by_type"`
			}
			if err := json.Unmarshal(e.Data, &counts); err != nil {
				r.check("audit drop counts", false, "%v", err)
				continue
			}
			fmt.Fprintf(w, "  evidence gap in %s: %d dropped (%d priority, %d low disk, %d write errors); by type %v; payload truncations %d\n", v.Name, counts.Count, counts.Required, counts.LowDisk, counts.WriteError, counts.ByType, counts.Truncated)
		}
		var header struct {
			Previous string `json:"previous_segment"`
		}
		json.Unmarshal(v.Events[0].Data, &header)
		if header.Previous != "" {
			fmt.Fprintf(w, "  evidence gap in %s: earlier audit segments rotated out\n", v.Name)
		}
		if len(v.Find("node_stop")) == 0 {
			fmt.Fprintf(w, "  %s: final drop counts unconfirmed (no node_stop)\n", v.Name)
		}
		st, ok := first(v, "node_start")
		if !ok {
			r.check("node_start in "+v.Name, false, "missing")
			continue
		}
		d := data[struct {
			Role   string
			Wallet chain.Address
			Card   *ident.AgentCard
		}](st)
		a := &actor{log: v, role: d.Role, wallet: d.Wallet, card: d.Card, id: v.Cert.ID()}
		if d.Card != nil {
			// The card must be the log author's own, for the role it claims: a
			// valid third-party card would lend its identity and attested model
			// family to this node (re-review R-H11).
			_, err := d.Card.Verify(evTime(st), pol)
			if err == nil && cardID(d.Card) != v.Cert.ID() {
				err = fmt.Errorf("card belongs to %s, not the log author %s", cardID(d.Card).Short(), v.Cert.ID().Short())
			}
			if err == nil && d.Card.Role != d.Role {
				err = fmt.Errorf("card role %q, node_start role %q", d.Card.Role, d.Role)
			}
			if err != nil {
				a.card = nil // never use a foreign or invalid card downstream
			}
			r.check("own card of "+v.Name, err == nil, "%s", errOr(err, func() string { return "role " + d.Role }))
		}
		if _, dup := actors[v.Name]; dup {
			r.check("unique node name "+v.Name, false, "two logs claim the same name")
			continue
		}
		actors[v.Name] = a
	}
	var client, server, rel, chn *actor
	var chainNodes []*actor
	for _, a := range actors {
		switch {
		case a.role == "chain":
			chainNodes = append(chainNodes, a)
			if chn == nil || a.log.Name == "chain" {
				chn = a
			}
		case a.role == "relay":
			rel = a
		case a.role == "agent" && len(a.log.Find("discovered")) > 0:
			client = a
		case a.role == "agent":
			server = a
		}
	}
	if !r.check("roles present", client != nil && server != nil && rel != nil && chn != nil && client.card != nil && server.card != nil && rel.card != nil, "client agent, server agent, relay, chain node (with cards)") {
		return r.done()
	}
	ids := map[ident.ID]bool{}
	for _, a := range actors {
		ids[a.id] = true
	}
	r.check("distinct identities per node", len(ids) == len(actors), "%d nodes: client %s, server %s, relay %s, %d chain node(s)", len(actors), client.id.Short(), server.id.Short(), rel.id.Short(), len(chainNodes))

	// 2. Chain replay.
	fmt.Fprintf(w, "\n2. Chain (independent replay from genesis: PoW, hybrid signatures, state roots)\n")
	raw, err := os.ReadFile(filepath.Join(dir, "chain.json"))
	var dump agent.ChainDump
	if err == nil {
		err = json.Unmarshal(raw, &dump)
	}
	if !r.check("chain dump readable", err == nil, "%s", errOr(err, func() string { return fmt.Sprintf("%d blocks", len(dump.Blocks)) })) {
		return r.done()
	}
	st, err := chain.Replay(dump.Params, dump.Blocks)
	if !r.check("replay valid", err == nil, "%s", errOr(err, func() string { return fmt.Sprintf("height %d, supply %d", st.Height, st.Supply()) })) {
		return r.done()
	}
	for _, cn := range chainNodes {
		if cn.log.Name == "chain" {
			continue
		}
		raw2, err := os.ReadFile(filepath.Join(dir, cn.log.Name+".json"))
		var d2 ChainDumpLite
		if err == nil {
			err = json.Unmarshal(raw2, &d2)
		}
		if err != nil {
			r.check("chain node "+cn.log.Name+" agrees", false, "%v", err)
			continue
		}
		// Nodes are stopped one after another, so tips may differ by in-flight blocks;
		// every block both dumps share up to 3 below the lower tip must be identical.
		hmin := min(len(d2.Blocks), len(dump.Blocks)) - 1
		ok := hmin > 3
		for h := 0; ok && h <= hmin-3; h++ {
			ok = d2.Blocks[h] != nil && d2.Blocks[h].Header.Hash() == dump.Blocks[h].Header.Hash() // null entry: fail, not panic (A7 Low 1)
		}
		r.check("chain node "+cn.log.Name+" agrees", ok, "independent full node: same best chain through height %d (its tip %d, main tip %d)", hmin-3, len(d2.Blocks)-1, len(dump.Blocks)-1)
	}
	r.check("conservation audit", st.Audit() == nil, "genesis %d + issued %d - burned %d = supply %d", st.Genesis, st.Issued, st.Burned, st.Supply())
	r.check("issuance < burn per settled value", dump.Params.IssueBps < dump.Params.BurnBps, "alpha=%d bps < b=%d bps", dump.Params.IssueBps, dump.Params.BurnBps)
	txByID := map[chain.Hash]*chain.Tx{}
	for _, b := range dump.Blocks {
		for _, t := range b.Txs {
			txByID[t.ID()] = t
		}
	}

	// 3. Model families.
	fmt.Fprintf(w, "\n3. Agents on different model families (operator-signed attestations)\n")
	ca, sa := client.card.Attestation, server.card.Attestation
	famOK := ca != nil && sa != nil && ca.ModelFamily != sa.ModelFamily
	r.check("attested families differ", famOK, "client %s/%s, server %s/%s", fam(ca), model(ca), fam(sa), model(sa))
	realModels := famOK && !strings.HasPrefix(ca.ModelFamily, "stub") && !strings.HasPrefix(sa.ModelFamily, "stub")
	r.check("real model backends (not stub)", realModels, "stub brains do not meet the success criterion")

	// 4. Discovery.
	fmt.Fprintf(w, "\n4. Discovery (DHT, signed cards)\n")
	disc, _ := first(client.log, "discovered")
	dd := data[struct {
		ServiceCard *ident.AgentCard `json:"service_card"`
		RelayCard   *ident.AgentCard `json:"relay_card"`
	}](disc)
	okS := dd.ServiceCard != nil && cardID(dd.ServiceCard) == server.id
	okR := dd.RelayCard != nil && cardID(dd.RelayCard) == rel.id
	if okS {
		_, e := dd.ServiceCard.Verify(evTime(disc), pol)
		okS = e == nil
	}
	r.check("client found server by capability", okS, "qa.answer -> %s", server.id.Short())
	r.check("client found relay by role", okR, "role:relay -> %s", rel.id.Short())
	pub, _ := first(server.log, "card_published")
	r.check("server published its card", data[struct {
		StoredAt int `json:"stored_at"`
	}](pub).StoredAt > 0, "stored at %d DHT nodes", data[struct {
		StoredAt int `json:"stored_at"`
	}](pub).StoredAt)

	// 5. Authentication.
	fmt.Fprintf(w, "\n5. Post-quantum authentication (session ids agree across independent logs)\n")
	ce, _ := first(client.log, "e2e_handshake")
	se, _ := first(server.log, "e2e_handshake")
	cd := data[map[string]string](ce)
	sd := data[map[string]string](se)
	r.check("end-to-end session A<->B", cd["sid"] != "" && cd["sid"] == sd["sid"] && cd["peer"] == server.id.String() && sd["peer"] == client.id.String(), "sid %s", short(cd["sid"]))
	co, _ := first(rel.log, "circuit_open")
	cod := data[map[string]any](co)
	r.check("relay circuit A->R->B", fmt.Sprint(cod["payer_session"]) == client.id.String() && fmt.Sprint(cod["rb_sid"]) == sd["rb_sid"] && fmt.Sprint(cod["target"]) == server.id.String(), "R-B sid %s", short(sd["rb_sid"]))
	r.check("relay saw only the tunnel", sd["via_relay"] == rel.id.String() && cd["via_relay"] == rel.id.String(), "A and B both logged the relay identity")

	// 6. Channels.
	fmt.Fprintf(w, "\n6. Payment channels (opened on-chain, confirmed)\n")
	chans := map[string]*chain.Channel{}
	for _, e := range client.log.Find("channel_open_submitted") {
		d := data[struct {
			Label string
			Cid   chain.Hash
			TxID  chain.Hash `json:"txid"`
			Payee chain.Address
		}](e)
		tx, inChain := txByID[d.TxID]
		ch := st.Channels[d.Cid]
		want := server.wallet
		if d.Label == "relay" {
			want = rel.wallet
		}
		ok := inChain && tx.Type == chain.TxChannelOpen && ch != nil && ch.Payer == client.wallet && ch.Payee == want
		r.check("channel "+d.Label+" open on chain", ok, "cid %s payer A payee %s deposit %d", short(d.Cid.String()), d.Label, depositOf(ch))
		chans[d.Label] = ch
	}
	// Both channels are required evidence: a missing one fails here, by name,
	// before the stages that need it are skipped (A7 High 5).
	for _, label := range []string{"service", "relay"} {
		if chans[label] == nil {
			r.check("channel "+label+" open on chain", false, "no channel_open_submitted for %q in the client log", label)
		}
	}
	if chans["service"] == nil || chans["relay"] == nil {
		return r.done()
	}
	payerAcct := st.Accounts[client.wallet]

	// 7. Paid requests.
	fmt.Fprintf(w, "\n7. Structured requests, paid per request (tokens verified against on-chain anchors)\n")
	served := map[string]evlog.Event{}
	for _, e := range server.log.Find("request_served") {
		served[data[struct {
			ReqID string `json:"req_id"`
		}](e).ReqID] = e
	}
	resps := map[string]evlog.Event{}
	for _, e := range client.log.Find("response_received") {
		resps[data[struct {
			ReqID string `json:"req_id"`
		}](e).ReqID] = e
	}
	paid, prevUnits := 0, uint64(0)
	sent := map[string]json.RawMessage{}
	var lastServiceUnits uint64
	for _, e := range client.log.Find("request_sent") {
		d := data[struct {
			ReqID  string          `json:"req_id"`
			Params json.RawMessage `json:"params"`
			Token  pay.Token       `json:"token"`
		}](e)
		sent[d.ReqID] = d.Params
		tokOK := tokenValid(dump.Params.ChainID, d.Token, chans["service"], payerAcct)
		incOK := d.Token.Units() == prevUnits+agent.PricePerCall
		se, wasServed := served[d.ReqID]
		var sigOK bool
		if wasServed {
			sdd := data[struct {
				loggedBodies
				Serial      *uint64   `json:"signer_serial"`
				ResponseSig []byte    `json:"response_sig"`
				Token       pay.Token `json:"token"`
			}](se)
			params := resolveBody(d.Params, sdd.Params)
			result := resolveBody(sdd.Result, data[loggedBodies](resps[d.ReqID]).Result)
			req := agent.CallReq{ReqID: d.ReqID, Capability: "qa.answer", Params: params, Token: d.Token}
			sigOK = params != nil && result != nil && server.log.VerifySignature(se, sdd.Serial, "svc-response", agent.RespTBS(agent.ReqHash(&req), result, d.Token.Units()), sdd.ResponseSig)
		}
		_, gotResp := resps[d.ReqID]
		ok := tokOK && incOK && wasServed && sigOK && gotResp
		r.check("request "+d.ReqID, ok, "token %d units valid=%v, +%d, served=%v, B-signed response=%v", d.Token.Units(), tokOK, d.Token.Units()-prevUnits, wasServed, sigOK)
		if ok {
			paid++
		}
		prevUnits = d.Token.Units()
		lastServiceUnits = d.Token.Units()
	}
	r.check("at least one paid request", paid > 0, "%d paid requests", paid)

	// 8. Relay earnings.
	fmt.Fprintf(w, "\n8. Relay node carried the traffic and was paid per KiB\n")
	relayBest := uint64(0)
	allTok := true
	for _, e := range rel.log.Find("relay_payment_accepted") {
		u := data[struct {
			TokenUnits uint64 `json:"token_units"`
		}](e).TokenUnits
		if u > relayBest {
			relayBest = u
		}
	}
	for _, e := range client.log.Find("relay_payment") {
		t := data[struct{ Token pay.Token }](e).Token
		if !tokenValid(dump.Params.ChainID, t, chans["relay"], payerAcct) {
			allTok = false
		}
	}
	r.check("relay tokens hash to on-chain anchor", allTok && relayBest > 0, "best token %d units", relayBest)
	cc, _ := first(rel.log, "circuit_closed")
	ccd := data[struct {
		BytesUp   uint64 `json:"bytes_up"`
		BytesDown uint64 `json:"bytes_down"`
		Paid      uint64 `json:"paid_units"`
		Owed      uint64 `json:"owed_units"`
	}](cc)
	r.check("relay forwarded bytes", ccd.BytesUp > 0 && ccd.BytesDown > 0, "%d bytes A->B, %d bytes B->A (ciphertext of the A-B session)", ccd.BytesUp, ccd.BytesDown)
	// B's last signed receipt bounds what A had to pay for.
	var lastRc agent.Receipt
	rcOK := true
	for _, e := range server.log.Find("request_served") {
		d := data[struct {
			Receipt agent.Receipt
			Serial  *uint64 `json:"signer_serial"`
		}](e)
		rc := d.Receipt
		if !server.log.VerifySignature(e, d.Serial, "delivery-receipt", rcTBS(rc), rc.Sig) {
			rcOK = false
		}
		lastRc = rc
	}
	r.check("B-signed delivery receipts valid", rcOK && lastRc.BytesFromPay > 0 && lastRc.BytesFromPay <= ccd.BytesUp, "last receipt: B received %d bytes (relay counted %d)", lastRc.BytesFromPay, ccd.BytesUp)

	// 9. Settlement.
	fmt.Fprintf(w, "\n9. On-chain settlement (claims, burn b, issuance alpha)\n")
	sc, rc := chans["service"], chans["relay"]
	r.check("service channel settled", sc.Closed && sc.ClaimedUnits == lastServiceUnits && sc.PaidPayee > 0, "claimed %d units = %d base units; payee got %d, burned %d, issued %d, refund %d", sc.ClaimedUnits, sc.ClaimedUnits*sc.Unit, sc.PaidPayee, sc.Burned, sc.Issued, sc.Refunded)
	r.check("relay channel settled, relay earned coins", rc.Closed && rc.ClaimedUnits == relayBest && rc.PaidPayee > 0, "claimed %d units; relay got %d base units, burned %d, issued %d", rc.ClaimedUnits, rc.PaidPayee, rc.Burned, rc.Issued)
	for _, ch := range []*chain.Channel{sc, rc} {
		x := ch.ClaimedUnits * ch.Unit
		if x > ch.Deposit {
			x = ch.Deposit
		}
		wb, wi := chain.SettlementSplit(x, dump.Params)
		r.check("settlement formula "+short(ch.Cid.String()), ch.Burned == wb && ch.Issued == wi && ch.PaidPayee == x-ch.Burned+ch.Issued && ch.Refunded == ch.Deposit-x && ch.Burned > ch.Issued, "X=%d: burn %d (>= bX), issue %d (= floor aX)", x, ch.Burned, ch.Issued)
	}
	// A claim_confirmed must name a claim tx on the replayed chain for the
	// logging node's own channel, not any tx that happens to exist (R-H11).
	validClaims := map[*actor]int{}
	for _, cl := range []struct {
		a  *actor
		ch *chain.Channel
	}{{server, sc}, {rel, rc}} {
		for _, e := range cl.a.log.Find("claim_confirmed") {
			d := data[struct {
				TxID chain.Hash  `json:"txid"`
				Cid  *chain.Hash `json:"cid"`
			}](e)
			tx, in := txByID[d.TxID]
			ok := in && tx.Type == chain.TxChannelClaim && tx.Cid != nil && *tx.Cid == cl.ch.Cid && (d.Cid == nil || *d.Cid == cl.ch.Cid)
			if ok {
				validClaims[cl.a]++
			}
			r.check("claim tx in replayed chain", ok, "%s (%s claim on channel %s)", short(d.TxID.String()), cl.a.log.Name, short(cl.ch.Cid.String()))
		}
	}

	// 10. Transport.
	fmt.Fprintf(w, "\n10. Every connection used the SRN post-quantum transport (no TLS)\n")
	total, srn, empty := WireCounts(actors)
	r.check("all raw sockets start with SRN magic", total > 0 && srn == total,
		"%d/%d socket openings that carried data (in+out) began with the SRN/0.1 handshake; %d opened and closed with no bytes (no protocol spoken)", srn, total, empty)

	// 11. Strict criteria (independent review C9): every check must be non-vacuous.
	fmt.Fprintf(w, "\n11. Strict checks (no vacuous passes)\n")
	capab := agent.QACapability()
	ps, _ := agent.ParseSchema(capab.ParamsSchema)
	rs, _ := agent.ParseSchema(capab.ResultSchema)
	schemaOK, nServed := true, 0
	for _, e := range server.log.Find("request_served") {
		d := data[struct {
			loggedBodies
			ReqID   string        `json:"req_id"`
			Receipt agent.Receipt `json:"receipt"`
		}](e)
		nServed++
		if ps.Validate(resolveBody(d.Params, sent[d.ReqID])) != nil || rs.Validate(resolveBody(d.Result, data[loggedBodies](resps[d.ReqID]).Result)) != nil || d.Receipt.SID != sd["sid"] {
			schemaOK = false
		}
	}
	// The client's own request_sent params are what the server's response
	// signature covers: they must match the schema and equal what the server
	// logged, and the client must have received exactly the served result (R-H11).
	for _, e := range client.log.Find("request_sent") {
		d := data[struct {
			ReqID  string          `json:"req_id"`
			Params json.RawMessage `json:"params"`
		}](e)
		se, ok := served[d.ReqID]
		re, ok2 := resps[d.ReqID]
		sdd := data[loggedBodies](se)
		rdd := data[loggedBodies](re)
		params := resolveBody(d.Params, sdd.Params)
		if !ok || !ok2 || ps.Validate(params) != nil || !sameJSON(params, resolveBody(sdd.Params, d.Params)) ||
			!sameJSON(resolveBody(rdd.Result, sdd.Result), resolveBody(sdd.Result, rdd.Result)) {
			schemaOK = false
		}
	}
	r.check("params/results match capability schemas; receipts bound to the A-B session", schemaOK && nServed > 0, "%d served requests; client params and results equal the server's", nServed)
	flagsOK, nResp := true, 0
	for _, e := range client.log.Find("response_received") {
		d := data[struct {
			SchemaValid bool `json:"schema_valid"`
			SigValid    bool `json:"response_sig_valid"`
			RcValid     bool `json:"receipt_sig_valid"`
		}](e)
		nResp++
		if !d.SchemaValid || !d.SigValid || !d.RcValid {
			flagsOK = false
		}
	}
	r.check("client validated every response", flagsOK && nResp == nServed, "%d responses checked by the client", nResp)
	relOK := dd.RelayCard != nil && dd.RelayCard.Role == "relay"
	if relOK {
		_, e := dd.RelayCard.Verify(evTime(disc), pol)
		relOK = e == nil
	}
	advertises := false
	if dd.ServiceCard != nil {
		for _, c := range dd.ServiceCard.Capabilities {
			if c.Name == capab.Name {
				advertises = true
			}
		}
	}
	r.check("relay card valid and service card advertises qa.answer", relOK && advertises, "")
	// Required events must carry the facts they claim (R-H11): a confirmed open
	// names its channel with enough confirmations at its on-chain height, before
	// the channel is first used; the relay handshake names this relay's circuit.
	need := func(v *evlog.Verified, typ string, min int) bool { return len(v.Find(typ)) >= min }
	firstIndex := func(v *evlog.Verified, typ string) int {
		for i, e := range v.Events {
			if e.Type == typ {
				return i
			}
		}
		return len(v.Events)
	}
	use := map[string]int{"service": firstIndex(client.log, "request_sent"), "relay": firstIndex(client.log, "relay_handshake")}
	confirmed := map[string]bool{}
	for i, e := range client.log.Events {
		if e.Type != "channel_open_confirmed" {
			continue
		}
		d := data[struct {
			Label  string     `json:"label"`
			Cid    chain.Hash `json:"cid"`
			Height uint64     `json:"height"`
			Confs  uint64     `json:"confirmations"`
		}](e)
		ch := chans[d.Label]
		if ch != nil && d.Cid == ch.Cid && d.Height == ch.Opened && d.Confs >= agent.Confirmations && i < use[d.Label] {
			confirmed[d.Label] = true
		}
	}
	co2 := data[struct {
		Circuit string `json:"circuit"`
	}](co)
	handshakeOK := false
	for _, e := range client.log.Find("relay_handshake") {
		d := data[struct {
			Relay   string `json:"relay"`
			Circuit string `json:"circuit"`
		}](e)
		if d.Relay == rel.id.String() && d.Circuit != "" && d.Circuit == co2.Circuit {
			handshakeOK = true
		}
	}
	r.check("required events present", handshakeOK && need(client.log, "relay_payment", 1) &&
		confirmed["service"] && confirmed["relay"] && validClaims[server] > 0 && validClaims[rel] > 0,
		"relay handshake on the relay's circuit, relay payments, 2 confirmed opens (cid, height, >= %d confirmations, before use), both claims confirmed", agent.Confirmations)
	wireAll := true
	for name, a := range actors {
		count, _, empty := WireCounts(map[string]*actor{name: a})
		if count == 0 && empty == 0 {
			wireAll = false
		}
	}
	r.check("every node logged its sockets", wireAll, "")
	confOK := true
	for _, ch := range []*chain.Channel{sc, rc} {
		if ch.ClosedHeight < ch.Opened+agent.Confirmations {
			confOK = false
		}
	}
	r.check("channels used only after confirmation", confOK, "settled >= open + %d blocks", agent.Confirmations)
	hybrid := true
	for _, a := range actors {
		if a.log.Cert.RootSuite == pqc.SigSession {
			hybrid = false
		}
	}
	r.check("all roots hybrid (lattice AND hash-based)", hybrid, "")

	fmt.Fprintf(w, "\nSummary: relay %s earned %d base units for %d bytes; service agent earned %d; burned %d, issued %d (floor %d, settlement %d)\n",
		rel.id.Short(), rc.PaidPayee, ccd.BytesUp+ccd.BytesDown, sc.PaidPayee, st.Burned, st.Issued, st.IssuedFloor, st.IssuedRelay)
	r.complete = true
	return r.done()
}

func (r *report) done() bool {
	fmt.Fprintf(r.w, "\n%d checks passed, %d failed\n", r.passed, r.failed)
	if !r.complete {
		fmt.Fprintln(r.w, "verification stopped before every mandatory stage ran")
	}
	if r.failed == 0 && r.complete {
		fmt.Fprintln(r.w, "VERIFIED")
		return true
	}
	fmt.Fprintln(r.w, "NOT VERIFIED")
	return false
}

// ChainDumpLite is the chain dump without params (other nodes' dumps).
type ChainDumpLite struct {
	Blocks []*chain.Block `json:"blocks"`
}

func tokenValid(chainID string, t pay.Token, ch *chain.Channel, payer *chain.Account) bool {
	if ch == nil || t.Cid != ch.Cid {
		return false
	}
	if t.Base == 0 {
		return t.Depth <= ch.N && chain.HCWalk(t.Cid, 0, t.Depth, t.Preimage) == ch.Anchor
	}
	cp := t.Checkpoint
	if cp == nil || payer == nil || cp.Base != t.Base || chain.CheckpointValid(cp, chainID, ch, payer.Suite, payer.Pub) != nil {
		return false
	}
	return t.Depth <= cp.N && chain.HCWalk(t.Cid, t.Base, t.Depth, t.Preimage) == cp.Anchor
}

func rcTBS(r agent.Receipt) []byte {
	return pqc.Encode([]byte("SRN-DeliveryReceipt-v1"), []byte(r.SID), u64b(r.BytesFromPay), u64b(r.BytesToPay))
}

func u64b(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

type loggedBodies struct {
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
}

// A marker records loss. Only the independently logged preimage can supply
// the bytes for signature and schema verification.
func resolveBody(body, peer json.RawMessage) json.RawMessage {
	var marker evlog.BodyMarker
	if !bytes.Contains(body, []byte(`"truncated"`)) || json.Unmarshal(body, &marker) != nil || !marker.Truncated {
		return body
	}
	if len(peer) != marker.Bytes || len(peer) == 0 {
		return nil
	}
	want, _ := json.Marshal(evlog.MarkBody(peer))
	if !sameJSON(body, want) {
		return nil
	}
	return peer
}

// sameJSON reports whether a and b are the same JSON value (object key order
// and whitespace ignored, numbers compared by their literal text).
func sameJSON(a, b json.RawMessage) bool {
	ca, okA := canonJSON(a)
	cb, okB := canonJSON(b)
	return okA && okB && ca == cb
}

func canonJSON(b json.RawMessage) (string, bool) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		return "", false
	}
	out, err := json.Marshal(v)
	return string(out), err == nil
}

func cardID(c *ident.AgentCard) ident.ID {
	cert, err := ident.DecodeCert(c.Cert)
	if err != nil {
		return ident.ID{}
	}
	return cert.ID()
}

func depositOf(c *chain.Channel) uint64 {
	if c == nil {
		return 0
	}
	return c.Deposit
}

func fam(a *ident.ModelAttestation) string {
	if a == nil {
		return "?"
	}
	return a.ModelFamily
}

func model(a *ident.ModelAttestation) string {
	if a == nil {
		return "?"
	}
	return a.ModelID
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func errOr(err error, f func() string) string {
	if err != nil {
		return err.Error()
	}
	return f()
}

var _ = hex.EncodeToString

// WireCounts counts "wire" events: total = openings that carried at least one
// byte, srn = those whose first bytes are the SRN/0.1 magic, empty = openings
// that closed without sending anything (e.g. a peer's dial that timed out).
// Any non-SRN byte is counted in total but not in srn, so it still fails.
func WireCounts(actors map[string]*actor) (total, srn, empty int) {
	for _, a := range actors {
		for _, e := range a.log.Find("audit_observations_dropped") {
			var d struct {
				Count int `json:"count"`
				SRN   int `json:"wire_srn"`
				Other int `json:"wire_other"`
				Empty int `json:"wire_empty"`
			}
			if json.Unmarshal(e.Data, &d) != nil || d.Count < 0 || d.SRN < 0 || d.Other < 0 || d.Empty < 0 ||
				d.SRN > d.Count || d.Other > d.Count-d.SRN || d.Empty > d.Count-d.SRN-d.Other || d.Count > math.MaxInt-total-empty {
				return 0, 0, 0
			}
			total += d.SRN + d.Other
			srn += d.SRN
			empty += d.Empty
		}
		for _, e := range a.log.Find("wire") {
			if total+empty == math.MaxInt {
				return 0, 0, 0
			}
			w := data[struct {
				SRN   bool   `json:"srn_magic"`
				First string `json:"first_bytes"`
			}](e)
			if w.First == "" && !w.SRN {
				empty++
				continue
			}
			total++
			if w.SRN {
				srn++
			}
		}
	}
	return
}
