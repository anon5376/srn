package walletsign_test

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/walletsign"
)

func TestTransferMatchesCLI(t *testing.T) {
	master := bytes.Repeat([]byte{42}, 32)
	s, err := walletsign.Signer(master, pqc.SigHyb1)
	if err != nil {
		t.Fatal(err)
	}
	// Independent keygen derivation contract for srn .seed files.
	derived := pqc.H("SRN-NODE-SEED", []byte("wallet"), master)
	native, err := pqc.NewSigner(agent.WalletSuite, derived[:])
	if err != nil || !bytes.Equal(native.Public(), s.Public()) {
		t.Fatal("wrong keygen identity")
	}
	w := node.NewWallet(s, nil, "srn-localnet-1")
	cli := node.NewWallet(native, nil, w.Chain)
	to := chain.Address{12}
	for _, pub := range [][]byte{nil, s.Public()} {
		acct := node.AccountView{Account: chain.Account{Balance: math.MaxUint64, Nonce: 9007199254740993, Pub: pub}, BaseFee: 2}
		tx, fee, err := walletsign.PrepareTransfer(w, to, chain.Coin, acct)
		if err != nil {
			t.Fatal(err)
		}
		want := &chain.Tx{Type: chain.TxTransfer, To: &to, Amount: chain.Coin}
		cli.Prepare(want, acct)
		if tx.ID() != want.ID() {
			t.Fatal("unsigned CLI transaction differs")
		}
		// Both native and web confirmations impose the reviewed fee cap.
		cli.FeeCap = fee
		cli.Prepare(want, acct)
		cli.FeeCap = 0
		tx.MaxFee = fee
		body, id, err := walletsign.SignTransfer(w, tx)
		if err != nil {
			t.Fatal(err)
		}
		if err := want.SignWith(native); err != nil {
			t.Fatal(err)
		}
		// ML-DSA randomizes its witness. Compare all signed bytes and the ID,
		// then verify each witness against the same native public key.
		var decoded chain.Tx
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded.SigningBytes(), want.SigningBytes()) || id != want.ID().String() {
			t.Fatal("signed transaction body or ID differs from CLI")
		}
		for _, sig := range [][]byte{decoded.Sig, want.Sig} {
			if err := pqc.Verify(want.Suite, native.Public(), want.SigningBytes(), sig); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, _, err := walletsign.PrepareTransfer(w, to, math.MaxUint64, node.AccountView{Account: chain.Account{Balance: math.MaxUint64}}); err == nil {
		t.Fatal("overflow allowed")
	}
}

func TestParseCoins(t *testing.T) {
	for input, want := range map[string]uint64{"0.00000029": 29, "1": chain.Coin, "0001.5": 150000000, "184467440737.09551615": math.MaxUint64} {
		got, err := walletsign.ParseCoins(input)
		if got != want || err != nil {
			t.Errorf("%q: got %d, %v", input, got, err)
		}
	}
	for _, s := range []string{"0", "", "1.", "-1", "+1", ".2", "1e8", "0.000000001", "184467440737.09551616", "184467440738", "1.a", " 1", "1.2.3", "NaN", "Inf"} {
		if _, err := walletsign.ParseCoins(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
