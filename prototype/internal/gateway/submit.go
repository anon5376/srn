package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/textproto"
	"strings"

	"srn/internal/chain"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/walletsign"
)

// A first-spend hybrid transfer, including its public key, fits in 32 KiB.
const maxSubmit = 32 << 10

func submitSuiteAllowed(suite uint16) bool { return suite == pqc.SigHyb1 || suite == pqc.SigHybFast }

func (s *Server) submit(w io.Writer, extra map[string]string, h textproto.MIMEHeader, body io.Reader, n int64) {
	fail := func(code int, message string) { writeJSON(w, code, extra, map[string]string{"error": message}) }
	if n > maxSubmit {
		fail(413, "signed transfer exceeds 32 KiB")
		return
	}
	if len(h.Values("Content-Type")) != 1 || !strings.EqualFold(h.Get("Content-Type"), "application/json") {
		fail(415, "expected Content-Type application/json")
		return
	}
	if !s.submitLimit.allow("submit", s.cfg.Now()) {
		fail(429, "submit rate limit reached")
		return
	}
	select {
	case s.submitSlots <- struct{}{}:
		defer func() { <-s.submitSlots }()
	default:
		fail(429, "submissions busy")
		return
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(body, raw); err != nil {
		fail(400, "incomplete signed transfer")
		return
	}
	var request walletsign.Submission
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF {
		fail(400, "expected one encoded transaction")
		return
	}
	tx := &request.Tx
	if tx.Type != chain.TxTransfer || tx.To == nil || tx.Amount == 0 || tx.Tip > tx.MaxFee || tx.ChainID == "" || len(tx.ChainID) > 64 ||
		tx.Payee != nil || tx.Deposit != 0 || tx.Unit != 0 || tx.Anchor != nil || tx.ChainN != 0 || tx.Expiry != 0 ||
		tx.Cid != nil || tx.Checkpoint != nil || tx.Depth != 0 || tx.Preimage != nil || tx.NameOp != nil {
		fail(400, "expected a transfer with a recipient and positive amount")
		return
	}
	if !submitSuiteAllowed(tx.Suite) || uint64(len(tx.Sig)) != pqc.SignatureSize(tx.Suite) {
		fail(400, "invalid transfer signature")
		return
	}
	// Bind the supplied key to the sender before touching the node.
	pub := tx.Pub
	if pub == nil {
		pub = request.SenderPub
	} else if request.SenderPub != nil {
		fail(400, "provide one sender public key")
		return
	}
	if len(pub) == 0 || chain.AddressOf(tx.Suite, pub) != tx.From || pqc.Verify(tx.Suite, pub, tx.SigningBytes(), tx.Sig) != nil {
		fail(400, "invalid transfer signature or sender")
		return
	}
	if s.cfg.Submit == nil {
		fail(503, "submission unavailable")
		return
	}
	id, err := s.cfg.Submit(tx)
	if err != nil {
		var remote *netx.RemoteError
		if errors.As(err, &remote) {
			fail(422, "chain node rejected transfer: "+remote.Msg[:min(len(remote.Msg), 256)])
			return
		}
		fail(502, "submission unacknowledged; check the transaction ID")
		return
	}
	if id != tx.ID() {
		fail(502, "node acknowledged a different transaction ID")
		return
	}
	writeJSON(w, 200, extra, map[string]any{"txid": id})
}

func (s *SRN) Submit(tx *chain.Tx) (chain.Hash, error) {
	var ack struct {
		TxID chain.Hash `json:"txid"`
	}
	err := s.call("chain.submit", tx, &ack)
	return ack.TxID, err
}
