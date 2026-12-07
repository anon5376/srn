package main

import (
	"encoding/hex"
	"errors"
	"strconv"
	"syscall/js"

	"srn/internal/chain"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/walletsign"
)

// The dedicated worker is destroyed on forget or pagehide, releasing the Go
// heap and all derived key material together. Only public results cross back.
func main() {
	var wallet *node.Wallet
	var quote *chain.Tx
	handle := func(req js.Value) (map[string]any, error) {
		switch req.Get("op").String() {
		case "load":
			wallet, quote = nil, nil
			input := req.Get("seed")
			if !input.InstanceOf(js.Global().Get("Uint8Array")) || input.Length() != 32 {
				return nil, errors.New("expected a 32-byte SRN seed")
			}
			var seed [32]byte
			js.CopyBytesToGo(seed[:], input)
			input.Call("fill", 0)
			defer clear(seed[:])
			signer, err := walletsign.Signer(seed[:], pqc.SigHyb1)
			if err != nil {
				return nil, err
			}
			wallet = node.NewWallet(signer, nil, "srn-localnet-1")
			return map[string]any{"address": wallet.Addr.String()}, nil
		case "quote":
			quote = nil
			if wallet == nil {
				return nil, errors.New("load a key first")
			}
			if req.Get("network").String() != wallet.Chain {
				return nil, errors.New("unexpected testnet chain ID")
			}
			b, err := hex.DecodeString(req.Get("to").String())
			if err != nil || len(b) != 32 {
				return nil, errors.New("expected a 64-character recipient address")
			}
			var acct node.AccountView
			amount, err := walletsign.ParseCoins(req.Get("coins").String())
			if err != nil {
				return nil, err
			}
			for field, dest := range map[string]*uint64{"nonce": &acct.Nonce, "balance": &acct.Balance, "baseFee": &acct.BaseFee} {
				*dest, err = strconv.ParseUint(req.Get(field).String(), 10, 64)
				if err != nil {
					return nil, errors.New("invalid " + field)
				}
			}
			hasPub := req.Get("hasPublicKey")
			if hasPub.Type() != js.TypeBoolean {
				return nil, errors.New("missing account key status")
			}
			if hasPub.Bool() {
				acct.Pub = []byte{}
			} // Prepare only tests for nil
			tx, fee, err := walletsign.PrepareTransfer(wallet, chain.Address(b), amount, acct)
			if err != nil {
				return nil, err
			}
			// Match the native browser wallet: cap the actual fee at the quote.
			tx.MaxFee = fee
			quote = tx
			return map[string]any{"to": tx.To.String(), "amount": strconv.FormatUint(amount, 10), "fee": strconv.FormatUint(fee, 10), "txid": tx.ID().String()}, nil
		case "sign":
			if quote == nil || quote.ID().String() != req.Get("txid").String() {
				return nil, errors.New("review the transfer first")
			}
			tx := quote
			quote = nil
			body, id, err := walletsign.SignTransfer(wallet, tx)
			return map[string]any{"encoded": body, "txid": id}, err
		}
		return nil, errors.New("unknown signer request")
	}
	js.Global().Set("srnWallet", js.FuncOf(func(_ js.Value, args []js.Value) any {
		result, err := handle(args[0])
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return result
	}))
	select {}
}
