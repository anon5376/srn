# SRN design brief: precise restatement, cruxes, decisions (v0.1 working draft)

Status labels used everywhere in this repo:
- **PROVED**: a written proof checked independently (Opus re-derivation) or a mechanized proof (ProVerif / TLC exhaustive within stated bounds).
- **TESTED**: code exercises the claim and passes; says nothing beyond the tested cases.
- **ASSUMED**: a stated hardness or environmental assumption, with source.
- **BROKEN**: a concrete attack exists. **OPEN**: neither.

SRN = "Split Relay Network", the machine-side protocol. One codebase, one binary (`srn`), Go 1.27 standard library plus Cloudflare CIRCL (SLH-DSA only).

## 0. Global assumptions and adversary

- A0 (network): asynchronous-at-worst, partially synchronous for liveness: after GST every honest message arrives within Δ_net. The adversary controls scheduling, can drop/delay/replay/inject any packet on any link it is on, and can run any number of nodes (Sybils) at the cost of their bandwidth/compute/stake.
- A1 (crypto): ML-KEM-1024 is IND-CCA2 (FIPS 203), ML-DSA-65/87 are SUF-CMA (FIPS 204), SLH-DSA-SHAKE-128s/256s are EUF-CMA (FIPS 205), SHAKE256/SHA3-256 behave as random oracles for the uses here, AES-256-GCM is a nonce-respecting AEAD. **No RSA, no ECC, no TLS, no X.509 anywhere.** Quantum adversary: polynomial-size quantum circuits; Grover-type quadratic speedup on any generic search.
- A2 (compute): honest parties hold > 1/2 of the effective PoW rate (we analyse selfish-mining thresholds separately).
- A3 (liveness of payees): a channel payee is online at least once in any window of W_claim blocks.

## 1. Cryptographic suite and agility

Every key, signature, KEM ciphertext, hash-chain anchor and address carries a 2-byte suite identifier. Initial registry:

| id | name | primitives | used for |
|---|---|---|---|
| 0x0101 | SIG-SESSION | ML-DSA-65 | node/agent session keys, receipts, handshake auth |
| 0x0201 | SIG-HYB-1 | ML-DSA-65 AND SLH-DSA-SHAKE-128s | accounts (coins), channel checkpoints |
| 0x0202 | SIG-HYB-ROOT | ML-DSA-87 AND SLH-DSA-SHAKE-256s | operator/agent root identities |
| 0x0301 | KEM-1 | ML-KEM-1024 | transport key exchange |
| 0x0401 | AEAD-1 | AES-256-GCM | transport records |
| 0x0501 | H-1 | SHA3-256 / SHAKE256 | hashing, KDF (SHAKE256-based, domain separated) |

Hybrid signatures are AND-composed: a hybrid signature is valid iff both component signatures verify on the same domain-separated message (which includes the suite id, so components cannot be stripped). Claim to prove: AND-composition is EUF-CMA if *either* component is.

Migration path: (1) every verifier holds a suite policy {accepted, deprecated(height), forbidden(height)}; (2) consensus can only *remove* acceptance of a suite after a scheduled height; (3) accounts migrate by spending to an address of a new suite; (4) emergency rule if ML-DSA breaks: hybrid accounts stay safe (SLH-DSA half holds); session keys switch to SLH-DSA-SHAKE-128f; (5) if SHA-3 breaks everything hash-based dies: declared OPEN (no third assumption family is standardized with acceptable sizes).

## 2. Transport (no TLS)

Parties: initiator I, responder R, each with a session signing key (SIG-SESSION) certified by a root identity. Handshake (SIGMA-I style with a KEM, TLS-1.3-like transcript signatures, encrypted identities):

```
M1 I->R: "SRN/0.1" | suite_list | ek_I (ML-KEM-1024 ephemeral) | n_I
          R: (ct, ss) = Encaps(ek_I); hs = KDF(ss, H(M1|ct|n_R))
M2 R->I: ct | n_R | AEAD_hs_r( cert_R | Sig_R(H(transcript)) | MAC_fk_r(H(transcript)) )
M3 I->R: AEAD_hs_i( cert_I | Sig_I(H(transcript)) | MAC_fk_i(H(transcript)) )
keys: (k_i2r, k_r2i) = KDF(ss, H(full transcript)); I deletes dk_I after M2.
```
Records: AES-256-GCM, 96-bit nonce = 32-bit zero || 64-bit counter, per-direction key, rekey via KDF ratchet every 2^20 records, length-prefixed frames ≤ 64 KiB.
Properties to prove (ProVerif): session-key secrecy, forward secrecy (long-term keys leaked after session), mutual injective agreement on (identities, keys, transcript), downgrade resistance on suite_list, initiator identity hidden from active attackers, responder identity hidden from passive attackers. Edge cases: duplicate n, replayed M1 (R state is fresh per connection so a replay just costs R one encaps; rate-limited), suite mismatch (abort), oversized frames (abort).
Crux: **authentication must not rely on any CA; identity is the key, so everything reduces to how a peer learns the right key (discovery binding).**

## 3. Identity

- Root identity: SIG-HYB-ROOT keypair. `id = SHA3-256("SRN-ID" | suite | pk_root)`.
- Operator binding: root of an *operator* signs `OperatorBinding{agent_id, operator_id, operator_descriptor_hash, not_before, not_after}`. Accountability = the operator's root key is the thing that loses reputation/stake.
- Session cert: root signs `SessionCert{id, session_pk (ML-DSA-65), kem? none, not_before, not_after, serial}`.
- Model attestation: `ModelAttestation{model_family, model_id, weights_digest | provider_model_ref, runtime, scan_reports[]}` signed by the operator root. `scan_reports[i] = {scanner_id, method (e.g. llmscan-style causal scan), report_digest, verdict, sig_scanner}`. Remote verification of *what weights are actually running* is impossible without a hardware root of trust, and current TEE attestation chains use ECDSA/RSA (excluded). So attestation is an **accountable claim**, not a proof. Labelled ASSUMED-by-accountability.
- Crux: **a key proves control, never honesty; the binding to an accountable operator is only as strong as the cost of creating a new operator.**

## 4. Discovery

Kademlia-style DHT over the SRN transport. node_id = SHA3-256(session_pk) (with optional static PoW to make ids costly). Records: signed `AgentCard{id, session_cert, operator_binding, model_attestation, capabilities[], endpoints[], prices[], seq, expiry}` stored at keys SHA3-256("cap" | capability_name). Readers verify every signature; storing nodes can drop records but cannot forge them. Edge cases: expired cards dropped, higher seq replaces lower, offline nodes time out and are evicted after r failed pings. Crux: **DHT eclipse/Sybil: an adversary with many ids near a key can hide records (availability), not forge them (integrity).**

## 5. Messaging

Inside an end-to-end SRN session: frames carry `Request{req_id, capability, schema_version, params(JSON validated against the capability schema), payment(token), deadline}` and `Response{req_id, status, result(JSON validated), receipt_sig?}`. The LLM never sets payment amounts or capability policy; code does (prompt-injection containment).

## 6. Chain

- Account model, `addr = suite | SHA3-256(pk)[:32]`. First outgoing tx publishes the pk (RegisterKey); later txs carry only signatures. Replay protection: `chain_id` and per-account `nonce` in every signed body.
- Tx types: Transfer, ChannelOpen, ChannelClaim, ChannelRefund, Coinbase (implicit).
- Fees: `fee = base_fee * size + tip`; base_fee adjusts per block toward a target size (EIP-1559 rule); base fee is burned; tip goes to the miner.
- Witnesses (signatures) are committed in the block (witness root) and may be pruned by non-archival nodes after F blocks.
- Consensus: Nakamoto heaviest-chain with a memory-hard Cuckoo-cycle PoW (edge generator = AES-256 in counter mode keyed by SHAKE256(header)), per-block difficulty adjustment, target block time τ.
- Crux: **every search-type PoW with cheap verification admits Grover-type quadratic speedup; the only levers are per-attempt quantum memory cost and the number of sequential quantum steps that fit in τ.**

## 7. Payment channels (hash-chain, unidirectional)

Parties: payer P, payee Q. Open: P locks deposit D on-chain with `ChannelOpen{cid, P, Q, D, unit u, anchor w_0, n, T_expiry}`; cid = H(P | nonce). Chain: w_n = seed, w_{i-1} = H("SRN-HC" | cid | i | w_i), anchor w_0 committed. Paying k units total = revealing w_k. Checkpoints: P may sign (SIG-HYB-1) `Checkpoint{cid, base c, new anchor a_c, n_c}` to cap on-chain verification cost; a claim is (latest checkpoint, preimage depth j ≤ n_c).
- Claim (by Q): valid iff height < T_expiry − Δ_safe, verifies the chain/ checkpoint, pays `min(k·u, D)` minus burn to Q, returns the rest to P, closes the channel. One claim per channel.
- Refund (by P): valid iff height ≥ T_expiry and no claim was included; returns D.
- Edge cases decided: D = 0 rejected; claim of 0 units allowed (refunds all to P); claim and refund can never both be valid in the same chain (disjoint height windows); a reorg that removes a claim before T_expiry − Δ_safe leaves Q time to re-submit iff Δ_safe ≥ reorg depth bound; P offline: no effect on Q; Q offline past the window: Q loses the claim (A3); simultaneous claims: first included wins, later invalid (channel closed).
- Crux: **with a unidirectional hash chain there is no stale state to publish; the only time-critical race is claim-vs-expiry under reorgs.**
- Double-spend across channels: each channel has its own escrow debited at open; no deposit backs two channels.

## 8. Relay and proof of relay

A circuit A→R→B: A–R and R–B are SRN transport sessions; A–B run an end-to-end SRN handshake inside relayed cells, so R sees only ciphertext. A pays R per KiB through an A→R channel. B returns end-to-end, B-signed delivery receipts `DeliveryReceipt{circuit, bytes_total, chunk_root}` that R cannot forge. A releases hash-chain tokens to R only for bytes B acknowledged; R extends at most a credit window Wc of unpaid bytes. Bounded loss: R loses ≤ Wc·price to a cheating A; A loses ≤ 0 for undelivered bytes (it pays on ack) but can be charged for bytes B received.
- Crux (the economy's crux): **a node can manufacture traffic to itself, and the resulting transcript is indistinguishable from genuine traffic.**
- Design response: rewards that come from *issuance* are bounded by fees that the same traffic *burns*: at settlement of a claim of value X, b·X is burned, (1 − b)·X goes to Q, α·X is newly issued to Q, with α < b. A self-dealer then loses (b − α)·X per unit of fake traffic regardless of identities. Claim to prove: under transcript indistinguishability, any Sybil-proof per-traffic issuance rule must satisfy issuance ≤ burn on every self-dealing cycle (impossibility of "rewarding real traffic only").

## 9. Monetary policy

Per block h: issuance I_h = E_floor(S_h) + α·X_h, burn B_h = b·X_h + base_fee_burn_h, where X_h is total value settled from channels and transfers in block h and S_h the supply. E_floor(S) = ε·S/blocks_per_year (constant-percentage tail, rewards never reach zero). ΔS_h = I_h − B_h. Supply shrinks when (b − α)·X_h + base_fee_burn_h > E_floor(S_h). Required: show rewards never vanish, fake traffic cannot raise supply, existence/stability of a supply equilibrium under usage models.

## 10. Prototype success criterion (from the brief)

Two agents on different model families (Claude via `claude -p`, GPT via `codex exec`; deterministic stub fallback that is labelled as NOT meeting the criterion), as separate OS processes on localhost: discover each other (DHT), authenticate (SRN handshake), open a payment channel (on-chain), exchange schema-validated requests paying per request, route through relay R that earns coins, settle on-chain; every event in a signed, hash-linked log checked by an independent `srn verify-log`. Every socket carries SRN framing; `go list -deps` of the binary must not contain crypto/tls, crypto/x509, crypto/ecdsa, crypto/ed25519, crypto/ecdh, crypto/rsa, crypto/elliptic.
