package wallet_test

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/node"
	"srn/internal/pqc"
)

// Verify the bytes the shipped Pages Function actually forwarded, including
// the randomized witness. All endpoints and the master seed are test fixtures.
func TestShippedWasmMatchesNativeWallet(t *testing.T) {
	nodeJS, err := exec.LookPath("node")
	if err != nil {
		t.Skip("headless Wasm test requires Node.js")
	}
	path := filepath.Join(t.TempDir(), "receipt.json")
	cmd := exec.Command(nodeJS, "--test", "send.test.mjs")
	cmd.Env = append(os.Environ(), "SRN_TEST_WASM_RECEIPT="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Node wallet test: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		TxID chain.Hash
		Tx   chain.Tx
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	signer, err := agent.WalletSigner(bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	w := node.NewWallet(signer, nil, "srn-localnet-1")
	to := chain.Address(bytes.Repeat([]byte{0x12}, 32))
	want := &chain.Tx{Type: chain.TxTransfer, To: &to, Amount: 9007199254740993}
	acct := node.AccountView{Account: chain.Account{Nonce: 9007199254740993, Balance: math.MaxUint64}, BaseFee: 1}
	w.Prepare(want, acct)
	fee, err := node.MinimumFee(want, acct.BaseFee)
	if err != nil {
		t.Fatal(err)
	}
	w.FeeCap = fee
	w.Prepare(want, acct)
	if !bytes.Equal(want.SigningBytes(), result.Tx.SigningBytes()) || want.ID() != result.TxID {
		t.Fatal("posted Wasm transaction differs from native transaction")
	}
	if err := pqc.Verify(want.Suite, signer.Public(), want.SigningBytes(), result.Tx.Sig); err != nil {
		t.Fatalf("Wasm witness: %v", err)
	}
}
