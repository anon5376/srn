package gateway

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"srn/internal/chain"
	"srn/internal/ident"
)

// /v1/network: the devices that advertise themselves in the SRN directory
// (the DHT, looked up by role) and the on-chain activity of the replayed
// ledger: transfers, paid channels to agents and relays, names.
//
// Never served: endpoints, IP addresses, full ids or keys. A card is shown by
// its short node id, role, model and capability names; the reach is only a
// category (direct, via a relay). Card text comes from whoever published the
// card, so it is cut short and stripped of control characters; the page shows
// it as text.

// Roles looked up in the directory, in display order.
var networkRoles = []string{"chain", "relay", "agent", "web"}

const (
	cardsFresh   = 60 * time.Second // directory lookups are cached this long
	cardsTimeout = 15 * time.Second
	listDevices  = 40 // devices listed (the counts cover all)
	listEvents   = 25 // newest transactions listed
	maxCapsShown = 6
)

type directory struct {
	lk      sync.Mutex // held for a lookup
	mu      sync.Mutex // guards the fields below
	at      time.Time  // last lookup attempt
	ok      time.Time  // when cards were last obtained
	cards   map[string][]*ident.AgentCard
	err     error
	running bool
	find    func(ctx context.Context, role string) ([]*ident.AgentCard, error) // tests
}

// Cards returns the verified cards advertised under each role. Only the first
// call waits for a lookup: later ones get the last result at once, and a
// result older than cardsFresh starts a new lookup in the background, so a
// slow directory never holds up a request.
func (w *WithSupply) Cards() (map[string][]*ident.AgentCard, time.Time, error) {
	d := &w.dir
	d.mu.Lock()
	first := d.at.IsZero()
	if !first && time.Since(d.at) >= cardsFresh && !d.running {
		d.running = true
		go w.lookupCards()
	}
	d.mu.Unlock()
	if first {
		w.lookupCards()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cards, d.ok, d.err
}

func (w *WithSupply) lookupCards() {
	d := &w.dir
	d.lk.Lock()
	defer d.lk.Unlock()
	defer func() { d.mu.Lock(); d.running = false; d.mu.Unlock() }()
	d.mu.Lock()
	fresh := !d.at.IsZero() && time.Since(d.at) < cardsFresh
	d.mu.Unlock()
	if fresh { // another caller just looked
		return
	}
	find := d.find
	if find == nil {
		find = w.findCards
	}
	ctx, cancel := context.WithTimeout(context.Background(), cardsTimeout)
	defer cancel()
	out := map[string][]*ident.AgentCard{}
	var err error
	for _, r := range networkRoles {
		cs, ferr := find(ctx, r)
		if ferr != nil {
			err = ferr
			break
		}
		out[r] = cs
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.at = time.Now()
	if err != nil {
		if d.cards == nil { // keep an earlier good list rather than show nothing
			d.err = err
		}
		return
	}
	d.cards, d.ok, d.err = out, d.at, nil
}

func (w *WithSupply) findCards(ctx context.Context, role string) ([]*ident.AgentCard, error) {
	n, _, err := w.conn()
	if err != nil {
		return nil, err
	}
	if n.DHT == nil {
		return nil, errors.New("gateway: no directory (the node has no DHT seed)")
	}
	return n.DHT.FindCapContext(ctx, "role:"+role), nil
}

type networkBackend interface {
	Supply() (*SupplyView, error)
	Cards() (map[string][]*ident.AgentCard, time.Time, error)
}

// cleanText cuts s to n runes and drops control and format characters.
func cleanText(s string, n int) string {
	var b strings.Builder
	k := 0
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if k == n {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		k++
	}
	return b.String()
}

func reach(endpoint string) string {
	switch {
	case strings.HasPrefix(endpoint, "relay:"):
		return "via relay"
	case endpoint == "nat-pending":
		return "connecting"
	default:
		return "direct"
	}
}

func shortAddr(a chain.Address) string { return a.String()[:12] }

type device struct {
	id, role string
	card     *ident.AgentCard
}

func (s *Server) network() (any, error) {
	be, ok := s.cfg.Backend.(networkBackend)
	if !ok {
		return nil, apiErr{404, "network statistics are not enabled on this gateway"}
	}
	v, err := be.Supply()
	if err != nil {
		return nil, err
	}
	m := map[string]any{"height": v.Height, "time_ms": v.Time, "coin": coinJSON(), "source": s.source()}

	// Devices: one entry per node id; a node seen under two roles keeps the first.
	payRoles := map[chain.Address]map[string]bool{} // pay address -> roles of the cards that use it
	price := map[chain.Address]uint64{}             // relay pay address -> price per KiB
	devs := map[string]any{"card_lifetime_hours": 12}
	cards, at, cerr := be.Cards()
	if cerr != nil {
		devs["error"] = "the directory did not answer; try again in a minute"
	} else {
		seen := map[string]bool{}
		var list []device
		byRole := map[string]int{}
		for _, r := range networkRoles {
			for _, c := range cards[r] {
				cert, err := ident.DecodeCert(c.Cert)
				if err != nil {
					continue
				}
				id := cert.ID().String()
				if seen[id] {
					continue
				}
				seen[id] = true
				byRole[r]++
				list = append(list, device{id: id, role: r, card: c})
				var pay chain.Address
				if pay.UnmarshalJSON([]byte(`"`+c.PayAddress+`"`)) == nil && pay != (chain.Address{}) {
					if payRoles[pay] == nil {
						payRoles[pay] = map[string]bool{}
					}
					payRoles[pay][r] = true
					if r == "relay" && c.PricePerKiB > 0 {
						price[pay] = c.PricePerKiB
					}
				}
			}
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].role != list[j].role {
				return slices.Index(networkRoles, list[i].role) < slices.Index(networkRoles, list[j].role)
			}
			return list[i].id < list[j].id
		})
		out := make([]map[string]any, 0, min(len(list), listDevices))
		for _, d := range list[:min(len(list), listDevices)] {
			e := map[string]any{"id": d.id[:12], "role": d.role, "reach": reach(d.card.Endpoint)}
			if a := d.card.Attestation; a != nil {
				if a.ModelID != "" {
					e["model"] = cleanText(a.ModelID, 60)
				}
				if a.ModelFamily != "" {
					e["model_family"] = cleanText(a.ModelFamily, 40)
				}
			}
			var caps []string
			for _, c := range d.card.Capabilities {
				if len(caps) == maxCapsShown {
					caps = append(caps, "+"+strconv.Itoa(len(d.card.Capabilities)-maxCapsShown)+" more")
					break
				}
				caps = append(caps, cleanText(c.Name, 40))
			}
			if caps != nil {
				e["capabilities"] = caps
			}
			if d.card.PricePerKiB > 0 {
				e["price_per_kib_atoms"] = strconv.FormatUint(d.card.PricePerKiB, 10)
			}
			out = append(out, e)
		}
		devs["total"] = len(list)
		devs["by_role"] = byRole
		devs["list"] = out
		devs["looked_up_ms"] = at.UnixMilli()
	}
	m["devices"] = devs

	// Activity: the kept transactions of the replayed chain.
	counts := map[string]int{}
	// One wallet can be the pay address of several cards (an operator's chain,
	// relay and web nodes): label it by the most specific role.
	roleOf := func(a chain.Address) string {
		for _, r := range []string{"agent", "relay", "web", "chain"} {
			if payRoles[a][r] {
				return r
			}
		}
		return ""
	}
	var toAgents, toRelays, toOthers uint64
	bytesApprox := new(big.Int)
	agentClaims, relayClaims, otherClaims := 0, 0, 0
	for _, e := range v.Events {
		k := e.Kind
		if strings.HasPrefix(k, "name_") {
			k = "name"
		}
		counts[k]++
		if e.Kind != chain.TxChannelClaim {
			continue
		}
		switch roleOf(e.To) {
		case "agent":
			toAgents += e.Amount
			agentClaims++
		case "relay":
			toRelays += e.Amount
			relayClaims++
			if p := price[e.To]; p > 0 { // billing rounds each call up, so this is an upper bound
				b := new(big.Int).Mul(new(big.Int).SetUint64(e.Amount), big.NewInt(1024))
				bytesApprox.Add(bytesApprox, b.Quo(b, new(big.Int).SetUint64(p)))
			}
		default: // a payee with no card in the directory now (offline, or never advertised)
			toOthers += e.Amount
			otherClaims++
		}
	}
	act := map[string]any{"transactions": len(v.Events), "counts": counts, "agent_payments": agentClaims, "relay_payments": relayClaims,
		"other_payments": otherClaims, "relayed_bytes_approx": bytesApprox.String()}
	atomsJSON(act, "paid_to_agents", toAgents)
	atomsJSON(act, "paid_to_relays", toRelays)
	atomsJSON(act, "paid_to_others", toOthers)
	if len(v.Events) > 0 {
		act["since_ms"] = v.Events[0].Time
	}
	recent := make([]map[string]any, 0, listEvents)
	for i := len(v.Events) - 1; i >= 0 && len(recent) < listEvents; i-- {
		e := v.Events[i]
		r := map[string]any{"height": e.Height, "time_ms": e.Time, "kind": e.Kind, "from": shortAddr(e.From)}
		if role := roleOf(e.From); role != "" {
			r["from_role"] = role
		}
		if e.To != (chain.Address{}) {
			r["to"] = shortAddr(e.To)
			if role := roleOf(e.To); role != "" {
				r["to_role"] = role
			}
		}
		if e.Amount > 0 {
			atomsJSON(r, "amount", e.Amount)
		}
		if e.Units > 0 {
			r["units"] = e.Units
		}
		recent = append(recent, r)
	}
	act["recent"] = recent
	m["activity"] = act
	return m, nil
}
