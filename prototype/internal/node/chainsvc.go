// Package node wires SRN services: the chain service (full node + miner) and
// the wallet client used by agents and relays to talk to it over SRN sessions.
package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/pqc"
)

// ChainService exposes chain.* RPC ops.
type ChainService struct {
	C       *chain.Chain
	Log     func(string, any)
	OnNewTx func(*chain.Tx) // gossip hook for newly admitted txs
}

type AccountView struct {
	Address chain.Address `json:"address"`
	chain.Account
	Height  uint64 `json:"height"`
	BaseFee uint64 `json:"base_fee"`
}

// NameQuery is the chain.name request.
type NameQuery struct {
	Name  string `json:"name"`
	Confs uint64 `json:"confs"` // 0 or 1 = tip state
}

// NameProofQuery is the chain.name_proof request.
type NameProofQuery struct {
	Name  string     `json:"name"`
	Block chain.Hash `json:"block"` // a stored block (any branch); zero = the tip
}

// NameProofReply carries the block header and the names proof against it.
type NameProofReply struct {
	Header chain.Header     `json:"header"`
	Proof  *chain.NameProof `json:"proof"`
}

// BestTipQuery is the chain.best_tip request: a fresh 256-bit challenge.
type BestTipQuery struct {
	Challenge chain.Hash `json:"challenge"`
}

// BestTipReply names the node's own current fully validated best tip,
// bound to the request's challenge (light clients, spec §5c.1).
type BestTipReply struct {
	Challenge chain.Hash   `json:"challenge"`
	Header    chain.Header `json:"header"`
}

type TxStatus struct {
	Pending  bool   `json:"pending,omitempty"`
	Included bool   `json:"included"`
	Height   uint64 `json:"height"`
	Confs    uint64 `json:"confirmations"`
}

func (s *ChainService) Handle(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
	switch op {
	case "chain.submit":
		tx, err := netx.Decode[chain.Tx](body)
		if err != nil {
			return nil, err
		}
		known := s.C.HasTx(tx.ID())
		if err := s.C.SubmitTx(&tx); errors.Is(err, chain.ErrTxIncluded) {
			// The same signed tx already executed: a retry after a lost reply gets
			// the original receipt, not a replay error (A7 Medium 1).
			return map[string]any{"txid": tx.ID()}, nil
		} else if err != nil {
			if errors.Is(err, chain.ErrBadSignature) {
				if s.Log != nil {
					log := func() {
						s.Log("peer_dropped", map[string]any{"peer": peer.ID().String(), "reason": "invalid transaction signature"})
					}
					return netx.AfterReply{Written: log, OnWriteError: log}, netx.ErrDropSession
				}
				return nil, netx.ErrDropSession
			}
			return nil, err
		}
		if !known && s.OnNewTx != nil {
			s.OnNewTx(&tx)
		}
		id := tx.ID()
		reply := map[string]any{"txid": id}
		if s.Log == nil {
			return reply, nil
		}
		record := func() {
			s.Log("tx_received", map[string]any{"txid": id, "type": tx.Type, "from": tx.From, "size": tx.Size(), "peer": peer.ID().String()})
		}
		return netx.AfterReply{Reply: reply, Written: record, OnWriteError: record}, nil
	case "chain.account":
		a, err := netx.Decode[chain.Address](body)
		if err != nil {
			return nil, err
		}
		_, st := s.C.Tip()
		v := AccountView{Address: a, Height: st.Height, BaseFee: st.BaseFee}
		if x, ok := st.Accounts[a]; ok {
			v.Account = *x
		}
		return v, nil
	case "chain.channel":
		cid, err := netx.Decode[chain.Hash](body)
		if err != nil {
			return nil, err
		}
		_, st := s.C.Tip()
		ch, ok := st.Channels[cid]
		if !ok {
			return nil, errors.New("no such channel")
		}
		return ch, nil
	case "chain.tx_status":
		id, err := netx.Decode[chain.Hash](body)
		if err != nil {
			return nil, err
		}
		h, confs, ok := s.C.TxConfirmations(id)
		return TxStatus{Included: ok, Height: h, Confs: confs, Pending: !ok && s.C.HasTx(id)}, nil
	case "chain.name":
		// The name state confs-1 blocks below the tip (SRN Names resolution).
		req, err := netx.Decode[NameQuery](body)
		if err != nil {
			return nil, err
		}
		if len(req.Name) > 255 {
			return nil, errors.New("chain.name: name too long")
		}
		return s.C.StateAtDepth(req.Confs).NameInfo(s.C.P, req.Name), nil
	case "chain.name_proof":
		// Names v0.2 light proofs: the names Merkle proof for name at a
		// block, checked by the client against that header's state root.
		req, err := netx.Decode[NameProofQuery](body)
		if err != nil {
			return nil, err
		}
		if len(req.Name) > 255 {
			return nil, errors.New("chain.name_proof: name too long")
		}
		id := req.Block
		if id == (chain.Hash{}) {
			b, _ := s.C.Tip()
			id = b.Header.Hash()
		}
		st, b := s.C.StateOf(id), s.C.Get(id)
		if st == nil || b == nil {
			return nil, errors.New("chain.name_proof: unknown block")
		}
		pr, err := st.NameProof(req.Name)
		if err != nil {
			return nil, err
		}
		return NameProofReply{Header: b.Header, Proof: pr}, nil
	case "chain.best_tip":
		req, err := netx.Decode[BestTipQuery](body)
		if err != nil {
			return nil, err
		}
		b, _ := s.C.Tip()
		return BestTipReply{Challenge: req.Challenge, Header: b.Header}, nil
	case "chain.tip":
		b, st := s.C.Tip()
		return map[string]any{"height": b.Header.Height, "hash": b.Header.Hash(), "supply": st.Supply(), "base_fee": st.BaseFee}, nil
	}
	return nil, fmt.Errorf("chain: unknown op %s", op)
}

// MineDuty is the fraction of wall time the miner may spend searching (0 < d <= 1).
// Below 1 the miner rests after each attempt so a small or burstable host keeps
// CPU for serving; ASERT lowers the difficulty to match, so blocks keep their
// target spacing. Set from `srn chain -mine-duty`.
var MineDuty = 1.0

// Miner mines on the tip until stopped, restarting when the tip changes.
func Miner(c *chain.Chain, miner chain.Address, stop *atomic.Bool, onMined func(*chain.Block)) {
	var tipChanged atomic.Uint64
	// Under the chain lock: AddBlock reads the hook concurrently (re-review R-M2).
	c.ChainOnBlock(func(*chain.Block, int) { tipChanged.Add(1) })
	nonce := uint64(time.Now().UnixNano())
	for !stop.Load() {
		gen := tipChanged.Load()
		// A child of a tip stamped at the future limit would be rejected by our
		// own AddBlock; wait (stop-aware) until the clock admits it (R-M4).
		tip, _ := c.Tip()
		if wait := c.TemplateReady(tip.Header.Time+1, time.Now().UnixMilli()); wait > 0 {
			time.Sleep(min(wait, 100*time.Millisecond))
			continue
		}
		tpl := c.BuildTemplate(miner, time.Now().UnixMilli())
		started := time.Now()
		ok := c.Mine(tpl, nonce, func() bool {
			return stop.Load() || tipChanged.Load() != gen || time.Since(started) > 3*time.Second
		})
		nonce += 1 << 20
		busy := time.Since(started)
		if ok {
			if err := c.AddBlock(tpl); err == nil && onMined != nil {
				onMined(tpl)
			}
		}
		// Rest after publishing, so a found block is never delayed. Only stop
		// ends the rest early: the cap is on CPU, whatever peers do.
		for end := time.Now().Add(dutyRest(busy, MineDuty)); time.Now().Before(end) && !stop.Load(); {
			time.Sleep(min(time.Until(end), 100*time.Millisecond))
		}
	}
}

// dutyRest is how long to rest after busy time spent mining so that mining
// takes fraction d of wall time. d outside (0, 1) means no rest.
func dutyRest(busy time.Duration, d float64) time.Duration {
	if d <= 0 || d >= 1 {
		return 0
	}
	return time.Duration(float64(busy) * (1 - d) / d)
}

// Wallet signs txs with an account key and submits them through a chain RPC client.
type Wallet struct {
	Signer pqc.Signer
	Addr   chain.Address
	RPC    interface {
		Call(string, any, any) error
		CallWithin(string, any, any, time.Duration) error
	}
	Chain string
	// Authorize may lower MaxFee or reject an outgoing transaction before signing.
	// A client with a spending limit reserves the full exposure here.
	Authorize       func(*chain.Tx) error
	FeeCap          uint64 // zero uses the ordinary wallet fee policy
	BeforeSubmit    func(*chain.Tx) error
	Submitted       func(*chain.Tx) error
	RecordRejected  func(*chain.Tx) error
	ReleaseRejected func(*chain.Tx)
	reg             bool
}

func NewWallet(s pqc.Signer, rpc *netx.Client, chainID string) *Wallet {
	return &Wallet{Signer: s, Addr: chain.AddressOf(s.Suite(), s.Public()), RPC: rpc, Chain: chainID}
}

func (w *Wallet) Account() (AccountView, error) {
	var v AccountView
	err := w.RPC.Call("chain.account", w.Addr, &v)
	return v, err
}

// Send fills nonce/fees, signs (hybrid) and submits; returns the txid.
func (w *Wallet) Send(tx *chain.Tx) (chain.Hash, error) {
	acct, err := w.Account()
	if err != nil {
		return chain.Hash{}, err
	}
	id, err := w.SendAt(tx, acct, nil)
	if tx.Type != chain.TxTransfer || !errors.Is(err, ErrNonceConflict) {
		return id, err
	}
	acct, err = w.Account()
	if err != nil {
		return id, err
	}
	return w.SendAt(tx, acct, nil)
}

// Prepare fills the fields that determine the signed size and miner fee.
func (w *Wallet) Prepare(tx *chain.Tx, acct AccountView) {
	tx.ChainID, tx.From, tx.Nonce, tx.Suite = w.Chain, w.Addr, acct.Nonce, w.Signer.Suite()
	tx.Pub = nil
	if acct.Pub == nil {
		tx.Pub = w.Signer.Public()
	}
	tx.Tip = 1000
	tx.MaxFee = math.MaxUint64
	if acct.BaseFee <= (math.MaxUint64-tx.Tip-60000)/120000 {
		tx.MaxFee = (acct.BaseFee*2+1)*60000 + tx.Tip
	}
	if tx.Type == chain.TxChannelRefund && w.FeeCap != 0 {
		tx.MaxFee = w.FeeCap
	} else if w.FeeCap != 0 {
		tx.MaxFee = min(tx.MaxFee, w.FeeCap)
	}
}

func MinimumFee(tx *chain.Tx, base uint64) (uint64, error) {
	size := uint64(len(tx.SigningBytes())) + pqc.SignatureSize(tx.Suite)
	if tx.MaxFee < tx.Tip || base > (tx.MaxFee-tx.Tip)/size {
		return 0, errors.New("miner fee cap below base fee times signed size plus tip")
	}
	return base*size + tx.Tip, nil
}

var ErrNonceConflict = errors.New("transaction nonce is no longer current")

func IsNonceConflict(err error) bool {
	var remote *netx.RemoteError
	return errors.Is(err, ErrNonceConflict) || errors.As(err, &remote) &&
		(strings.HasPrefix(remote.Msg, "tx: bad nonce ") || remote.Msg == "tx: key already registered; pub must be omitted")
}

// SendAt uses the same snapshot as any nonce-dependent channel commitment.
// beforeSubmit durably records the signed opening before its first network write.
func (w *Wallet) SendAt(tx *chain.Tx, acct AccountView, beforeSubmit func(*chain.Tx) error) (chain.Hash, error) {
	w.Prepare(tx, acct)
	if _, err := MinimumFee(tx, acct.BaseFee); err != nil {
		return chain.Hash{}, err
	}
	if w.Authorize != nil {
		if err := w.Authorize(tx); err != nil {
			return chain.Hash{}, err
		}
	}
	if err := tx.SignWith(w.Signer); err != nil {
		if w.ReleaseRejected != nil {
			w.ReleaseRejected(tx)
		}
		return chain.Hash{}, err
	}
	if beforeSubmit != nil {
		if err := beforeSubmit(tx); err != nil {
			if w.ReleaseRejected != nil {
				w.ReleaseRejected(tx)
			}
			return chain.Hash{}, err
		}
	}
	if w.BeforeSubmit != nil {
		if err := w.BeforeSubmit(tx); err != nil {
			if w.ReleaseRejected != nil {
				w.ReleaseRejected(tx)
			}
			return chain.Hash{}, err
		}
	}
	return w.SubmitSigned(tx)
}

// SubmitSigned retries a recorded witness without preparing or signing a replacement.
func (w *Wallet) SubmitSigned(tx *chain.Tx) (chain.Hash, error) {
	if tx.From != w.Addr || tx.ChainID != w.Chain || len(tx.Sig) == 0 {
		return chain.Hash{}, errors.New("saved transaction does not match wallet")
	}
	id := tx.ID()
	var r struct {
		TxID chain.Hash `json:"txid"`
	}
	if err := w.RPC.Call("chain.submit", tx, &r); err != nil {
		var remote *netx.RemoteError
		if (tx.Type == chain.TxChannelOpen || tx.Type == chain.TxTransfer) && IsNonceConflict(err) {
			// Admission also considers the mempool, while chain.account reports
			// a confirmed tip. Give the competing nonce time to confirm.
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				var now AccountView
				if e := w.RPC.CallWithin("chain.account", w.Addr, &now, time.Until(deadline)); e != nil {
					break
				}
				if now.Nonce > tx.Nonce {
					var status TxStatus
					left := time.Until(deadline)
					if left <= 0 || w.RPC.CallWithin("chain.tx_status", id, &status, left) != nil {
						break
					}
					if status.Included {
						return id, nil
					}
					if w.ReleaseRejected != nil {
						w.ReleaseRejected(tx)
					}
					if w.RecordRejected != nil {
						if err := w.RecordRejected(tx); err != nil {
							return id, err
						}
					}
					return id, ErrNonceConflict
				}
				time.Sleep(min(250*time.Millisecond, time.Until(deadline)))
			}
		}
		if errors.As(err, &remote) && w.RecordRejected != nil {
			if recordErr := w.RecordRejected(tx); recordErr != nil {
				return id, recordErr
			}
		}
		return id, fmt.Errorf("submission failed or was not acknowledged (txid=%s): %w", id, err)
	}
	if r.TxID != id {
		return id, fmt.Errorf("unexpected submission acknowledgement (txid=%s)", id)
	}
	if w.Submitted != nil {
		return id, w.Submitted(tx)
	}
	return id, nil
}

// TxStatus reports whether tx id is on the best chain and how deep.
func (w *Wallet) TxStatus(id chain.Hash) (TxStatus, error) {
	var st TxStatus
	err := w.RPC.Call("chain.tx_status", id, &st)
	return st, err
}

// WaitConfs polls until the tx has at least n confirmations.
func (w *Wallet) WaitConfs(id chain.Hash, n uint64, timeout time.Duration) (TxStatus, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var st TxStatus
		// Each poll ends by the overall deadline (A9-M7).
		if err := w.RPC.CallWithin("chain.tx_status", id, &st, time.Until(deadline)); err != nil {
			return st, err
		}
		if st.Included && st.Confs >= n {
			return st, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return TxStatus{}, errors.New("timeout waiting for confirmations")
}

func (w *Wallet) Channel(cid chain.Hash) (*chain.Channel, error) {
	var ch chain.Channel
	err := w.RPC.Call("chain.channel", cid, &ch)
	return &ch, err
}
