// The Pages signer shares key derivation, transaction preparation, and signing
// with srn transfer. Its wallet has no RPC client.
package walletsign

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"srn/internal/chain"
	"srn/internal/node"
	"srn/internal/pqc"
)

// ParseCoins converts a positive LTX decimal to atoms without rounding.
func ParseCoins(value string) (uint64, error) {
	const precision = 8 // chain.Coin = 10^8
	whole, fraction, point := strings.Cut(value, ".")
	if whole == "" || point && fraction == "" || len(fraction) > precision || strings.Trim(whole+fraction, "0123456789") != "" {
		return 0, errors.New("enter a positive amount with up to eight decimal places")
	}
	atoms, err := strconv.ParseUint(whole+fraction+strings.Repeat("0", precision-len(fraction)), 10, 64)
	if err != nil || atoms == 0 {
		return 0, errors.New("amount out of range")
	}
	return atoms, nil
}

// Signer derives the wallet subkey of an srn keygen master seed.
func Signer(master []byte, suite uint16) (pqc.Signer, error) {
	if len(master) != 32 {
		return nil, errors.New("invalid wallet seed")
	}
	derived := pqc.H("SRN-NODE-SEED", []byte("wallet"), master)
	defer clear(derived[:])
	return pqc.NewSigner(suite, derived[:])
}

func PrepareTransfer(w *node.Wallet, to chain.Address, amount uint64, account node.AccountView) (*chain.Tx, uint64, error) {
	if amount == 0 {
		return nil, 0, errors.New("enter a positive amount")
	}
	tx := &chain.Tx{Type: chain.TxTransfer, To: &to, Amount: amount}
	w.Prepare(tx, account)
	fee, err := node.MinimumFee(tx, account.BaseFee)
	if err != nil {
		return nil, 0, err
	}
	if amount > math.MaxUint64-fee || amount+fee > account.Balance {
		return nil, 0, errors.New("insufficient balance for amount and fee")
	}
	return tx, fee, nil
}

// Submission includes a verification key outside the signed transaction for
// repeat spends, where consensus requires tx.Pub to be absent.
type Submission struct {
	chain.Tx
	SenderPub []byte `json:"sender_pub,omitempty"`
}

func SignTransfer(w *node.Wallet, tx *chain.Tx) (string, string, error) {
	if err := tx.SignWith(w.Signer); err != nil {
		return "", "", err
	}
	request := Submission{Tx: *tx}
	if tx.Pub == nil {
		request.SenderPub = w.Signer.Public()
	}
	body, err := json.Marshal(request)
	return string(body), tx.ID().String(), err
}
