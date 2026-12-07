# SRN prototype

A Go 1.27 implementation of the machine-internet protocol in `../spec/protocol-v0.1.md`. It covers:
- post-quantum identities and transport (ML-KEM-1024, ML-DSA, SLH-DSA, AES-256-GCM, SHA-3), with no TLS, no CAs, RSA or ECC;
- a Kademlia-style DHT;
- relay circuits paid per KiB;
- hash-chain payment channels;
- a Cuckoo-cycle proof-of-work chain with burn-bounded issuance;
- LLM agents;
- an independent run verifier.

## Run the demo

```sh
./run_demo.sh                 # agent A = Claude (claude CLI), agent B = GPT (codex CLI)
OFFLINE=1 ./run_demo.sh       # deterministic stub brains; protocol checks pass, model-family check fails by design
```

Requirements:
- Go ≥ 1.26 (for `crypto/mldsa` and `crypto/mlkem`).
- For the real-model run, logged-in `claude` and `codex` CLIs.

What runs: four OS processes on 127.0.0.1.
- **chain**: miner and DHT seed.
- **relay**: earns per KiB forwarded.
- **agent-b**: a GPT agent selling `qa.answer`.
- **agent-a**: a Claude agent that does the work in six steps:
  1. discovers B and the relay through the DHT;
  2. authenticates with SRN handshakes;
  3. opens two hash-chain channels on-chain and waits for confirmations;
  4. tunnels an end-to-end session to B through the relay;
  5. pays per request and per KiB;
  6. waits for both payees to settle on-chain.

Before opening either channel the payer verifies a fresh service-signed quote and the relay session. For v0.1.0 quotes it reserves an extra ten minutes before the earliest certificate expiry. It checks the authenticated tunnel lifetime again before paying for an answer.

Long-running nodes re-replicate stored cards and name records hourly and to newly discovered close peers. With `-data DIR`, they reload and verify unexpired replicas from `DIR/dht` on startup.

Every process writes a signed, hash-linked event log to `run/`, and the chain node dumps its chain. `srn verify-log -dir run` re-verifies everything from those files alone:
- every log signature;
- the chain, replayed from genesis (PoW, every hybrid signature, state roots);
- matching session IDs across independent logs;
- every payment token against the on-chain anchors;
- the settlement formulas and conservation;
- SRN framing on every socket.

It prints `VERIFIED` or `NOT VERIFIED`.

## Tests

```sh
GOPROXY=off go test ./...                       # unit tests: pqc, transport, chain, evlog
go list -deps ./cmd/srn | grep -E '^crypto/(tls|x509|rsa|ecdsa|ed25519|ecdh|elliptic|dsa)$'   # must print nothing
```

## Layout

| package | role |
|---|---|
| internal/pqc | suite registry, hybrid AND signatures, SHA3/SHAKE hashing and KDF |
| internal/ident | roots, session certs, operator bindings, model attestations, agent cards |
| internal/transport | SRN/0.1 handshake (ML-KEM-1024 + ML-DSA-65, SIGMA-I) and AES-256-GCM records |
| internal/netx | listeners/dialers (SRN only), JSON RPC in records, session hijack for tunnels |
| internal/dht | Kademlia-style discovery of signed cards |
| internal/chain | accounts, txs, blocks, Cuckoo-AES PoW, integer ASERT, channels, burn/issuance |
| internal/pay | payer/payee ends of hash-chain channels |
| internal/relay | circuit splice, per-KiB meter with credit window, payer tunnel |
| internal/agent | node runtime, LLM brains, capability schemas, client/server agents |
| internal/evlog | signed hash-linked event log |
| internal/verify | third-party run verifier |
