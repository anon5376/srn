# SRN prior-art survey

Date: 2026-12-06. Every source below was accessed on 2026-12-06 unless its entry says otherwise.
Feeds: `spec/design-brief.md` (v0.1). Section numbers in the brief are written "brief §n".

## How to read this file

- **Method.** Seven research passes, one per area, each told to read the primary source (standard, paper, spec, source code, official docs) and to mark anything it could not open as `UNVERIFIED`. I then re-checked six of the claims with the most weight, all post-2025 facts, directly against the primary text: Go 1.27's `crypto/mldsa` (go.dev/doc/go1.27), NIST IR 8547 final (October 2026 PDF, §4 timeline text), Helium HIP-10's "$21,000 worth of HNT by purchasing $145 worth of DC" (HIP text line 55), Tromp's TMTO bounty ("paid out on April 30", "closer to half an order of magnitude", README lines 143–149), Pocket PIP-41's "mint ratio is 0.975" (docs.pocket.network/token/pip-41), and RFC 10024 (rfc-editor.org, Standards Track, August 2026). All six matched.
- **Source numbering is local to each section.** "[5]" in §5 means source 5 of §5's list. The two key lists at the end (§9, §10) give full citations, so they stand on their own.
- **Verification level** is stated on every source: "read primary", "read abstract only", or "secondary". `UNVERIFIED` marks claims seen only in search snippets or blocked pages. Each section ends with its own "Not found / unverified" list.
- **"Analysis" / "my inference" / "SRN analysis"** marks reasoning by the research pass from cited mechanisms. No source states it. Treat it as a hypothesis for SRN to prove or test, not as prior art.
- Pocket Network and Helium HIP-10 were read independently by two passes (§4A and §4B). Their figures agree.

## Summary: what matters for SRN

1. **SRN's relay-reward rule (burn b·X, issue α·X, α < b) is prior art, not new.** Pocket Network's Shannon upgrade burns the app's payment and mints back 97.5% (PIP-41, mint ratio 0.975, 2026). Pocket's own docs describe SRN's exact attack ("mint an unbounded number of new tokens for themselves by sending fake traffic") and call it "non-trivial". Helium HIP-10 (2020) capped data rewards at 1:1 with burned credits after one hotspot turned $145 of traffic into about $21,000 of rewards. SRN can claim novelty only for a proof, not for the rule (§4A, §4B).
2. **No paper proves SRN's impossibility claim** ("any Sybil-proof per-traffic issuance rule must satisfy issuance ≤ burn on every self-dealing cycle"). The nearest formal results are about reputation, or about Sybils re-slicing a reward someone else funded: Babaioff et al. 2012, Cheng–Friedman 2005, Seuken–Parkes 2011. Frame it as a no-arbitrage lemma. Its bound has to count everything one entity can capture from a settlement (payee share, miner share, side benefits such as reputation or selection weight) plus channel fees (§4A).
3. **Every fixed reward pool split by self-reportable volume got wash-farmed.** Helium before HIP-10, LooksRare (over 80% of reward-claiming wash operations profitable, mean gain $1.055M), Filecoin Plus ("fake client demand", deprecated 2026). Every project that tried to *detect* real demand fell back on humans: denylists, notaries, permissioned app stakes. That route is closed to a permissionless network (§4B).
4. **Payment channels.** SRN's one-escrow-per-channel design avoids the cross-payee double-spend that probabilistic payments can only deter, never prevent (Orchid, Pass–shelat, DAM, MicroCash). The risk SRN inherits is the Lightning-family one: an on-chain action due before a public deadline. That class has been attacked through congestion (Flood & Loot, 85 channels in its model), eclipse (time-dilation, about 2 hours) and mempool tricks (replacement cycling, four CVEs) (§3).
5. **The brief's Δ_safe does not do what brief §7 says,** by the payment-channel pass's analysis. It sets how deep a reorg must be to flip a confirmed claim into a refund. It does not give Q time to re-submit. SRN needs a separate payee deadline, such as BOLT 2's 2R+G+S. Claims must also be Q-authorized by consensus, or P, who knows every preimage, can front-run with a 0-unit claim (§3; analysis, not a sourced result).
6. **PoW and quantum.** Grover's √ speedup is provably optimal for black-box search (BBBV 1997, Zalka 1999), and S parallel quantum machines gain only √S. Tromp's README says Cuckoo Cycle is "immune from quantum speedup by Grover's search algorithm", but no paper backs this: it is OPEN. The defensible statement is a √A speedup over A graph attempts, with each quantum query holding about N bits of graph state coherently. Cuckoo's classical memory-hardness margin shrank in 2025 to "closer to half an order of magnitude" (§5).
7. **Consensus assumptions.** The selfish-mining profit threshold is 1/3 at γ=0 and 1/4 with random tie-breaking (0.2321 under optimal strategies), and it falls to 0 with γ=1 or with propagation delay. Grover mining also breaks Poisson block arrivals (Sattath). Brief A2's "> 1/2" is not the operative bound (§5).
8. **The PQ stack is buildable today.** Go ≥ 1.27 (released 2026-08-19) has ML-KEM-768/1024, ML-DSA-44/65/87 and SHA-3/SHAKE in the standard library. Only SLH-DSA needs CIRCL. A PQ SIGMA-I handshake with ML-KEM-1024 and ML-DSA-87 is about 17.6 KB (about 13.7 KB with ML-DSA-65), far beyond one UDP datagram. libp2p cannot meet a no-ECC rule (§1–2).
9. **NIST IR 8547 (final, October 2026)** makes ECDSA, EdDSA, RSA and DH/ECDH "Deprecated after 2030 / Disallowed after 2035". FIPS 206 (FN-DSA) and FIPS 207 (HQC) have no published draft (§1).
10. **No agent protocol and no shipping TEE attestation is post-quantum.** That covers A2A, MCP, x402, AP2, ACP and Visa TAP; SGX/TDX use ECDSA P-256, SEV-SNP uses P-384, and the H100 identity key is ECC-384. So brief §3's "attestation is an accountable claim" is forced, not a choice. LLMScan is a white-box detector that needs model internals, so a remote peer cannot run it (§7).
11. **The DHT needs costly identities.** Ethereum's discovery was eclipsed with "only two hosts, each with a single IP address", because node IDs were free keys, and ML-DSA keys are just as free. Use S/Kademlia puzzles, per-IP limits, Bitcoin's eclipse countermeasures and disjoint-path lookups (§7).
12. **Monetary policy.** Burn only works while demand for block space is high: Ethereum went from about −456k ETH net (April 2024) to about +1.76M ETH net (Dec 2026, derived) after demand moved to blobs. SRN's constant-percentage tail has precedents in Solana's 1.5% terminal rate and Cosmos x/mint's 7% minimum. Monero's tail (0.6 XMR per block) is constant-absolute, which is a different commitment (§6).

---

## 1–2. Post-quantum cryptography status (item 1) and PQ transports (item 2)

All access dates: 2026-12-06. Sources are numbered globally ([S1], [S2], ...) so the closing sections can cite them. FIPS PDFs and IR 8547 were downloaded and text-extracted locally (pdftotext); table numbers and figures are quoted from that text.

---

### Part 1: PQ crypto status

#### FIPS 203: ML-KEM
- **What it is:** NIST's module-lattice KEM standard, derived from CRYSTALS-Kyber. Published August 13, 2024; "becomes effective immediately upon final publication" (Announcement §11) [S1].
- **Mechanism:** Three approved parameter sets (FIPS 203 §8, Table 2): ML-KEM-512 (k=2, RBG strength 128), ML-KEM-768 (k=3, 192), ML-KEM-1024 (k=4, 256). n=256, q=3329 throughout [S1].
  - **Sizes in bytes, FIPS 203 Table 3 ("Sizes (in bytes) of keys and ciphertexts of ML-KEM")** [S1]:

    | Parameter set | encapsulation key | decapsulation key | ciphertext | shared secret |
    |---|---|---|---|---|
    | ML-KEM-512 | 800 | 1632 | 768 | 32 |
    | ML-KEM-768 | 1184 | 2400 | 1088 | 32 |
    | ML-KEM-1024 | 1568 | 3168 | 1568 | 32 |
  - Security categories: ML-KEM-512 = 1, ML-KEM-768 = 3, ML-KEM-1024 = 5 (IR 8547 final, Table 5) [S8].
- **Proves / assumes:** IND-CCA2 KEM under MLWE. FIPS 203 Announcement §13 says KEM guarantees "only hold under certain conditions (see SP 800-227)", including secrecy of both parties' randomness, the decapsulation key and the shared secret [S1]. NIST "recommends using ML-KEM-768 as the default parameter set" (IR 8547 final §4.1.2) [S8].
- **Strongest known attack / failure:** No structural break found in the sources read. Implementation timing leaks (e.g. "KyberSlash", 2024) are known in the community but **UNVERIFIED** here (not opened).
- **SRN should take / avoid:**
  - ML-KEM-1024 is in spec and in Go stdlib (see Go item). Wire cost per KEM exchange is 1568 B (ek) + 1568 B (ct).
  - Store decapsulation keys in seed form (Go uses a 64-byte d||z seed) rather than the 3168-byte expanded form [S13].
- **Sources:** see [S1], [S8], [S13].

#### FIPS 204: ML-DSA
- **What it is:** NIST's module-lattice signature standard, derived from CRYSTALS-Dilithium. Published August 13, 2024 [S2].
- **Mechanism:** Parameter sets in FIPS 204 §4 Table 1: ML-DSA-44 (k,l)=(4,4), claimed Category 2; ML-DSA-65 (6,5), Category 3; ML-DSA-87 (8,7), Category 5. Expected signing-loop repetitions 4.25 / 5.1 / 3.85 [S2].
  - **Sizes in bytes, FIPS 204 Table 2 ("Sizes (in bytes) of keys and signatures of ML-DSA")** [S2]:

    | Parameter set | private key | public key | signature |
    |---|---|---|---|
    | ML-DSA-44 | 2560 | 1312 | 2420 |
    | ML-DSA-65 | 4032 | 1952 | 3309 |
    | ML-DSA-87 | 4896 | 2592 | 4627 |
  - FIPS 204 §4 (just above Table 2): "one can store only the 32-byte seed ξ, which is sufficient to generate the other parts of the private key" [S2].
  - IR 8547 final Table 3 note 2: ML-DSA-44 drops to Category 1 if the approved RBG has less than 192 bits of security [S8].
- **Proves / assumes:** EUF-CMA under MLWE/MSIS (claimed categories as above). FIPS 204 also defines a pre-hash variant. IR 8547 final §4.1.1 says the pre-hash digest must provide at least the parameter set's classical strength [S2][S8].
- **Strongest known attack / failure:** None found in the sources read (FIPS 204, IR 8547).
- **SRN should take / avoid:**
  - ML-DSA-65 signature is 3309 B and the public key 1952 B; ML-DSA-87 is 4627 B and 2592 B. Budget for these in every handshake that carries the public key inline.
  - Persist only the 32-byte seed; Go's `crypto/mldsa` uses exactly this (`PrivateKeySize` = 32) [S14].
- **Sources:** [S2], [S8], [S14].

#### FIPS 205: SLH-DSA (and draft SP 800-230)
- **What it is:** NIST's stateless hash-based signature standard, derived from SPHINCS+. Published and effective August 13, 2024 [S3].
- **Mechanism:** Approves 12 parameter sets (FIPS 205 §11, Table 2). Each of the six size/speed sets comes in a SHA2 and a SHAKE instantiation. Private key = SK.seed, SK.prf, PK.seed, PK.root = 4n bytes; public key = PK.seed, PK.root = 2n bytes (FIPS 205 §9.1, Figures 15-16) [S3].
  - **FIPS 205 Table 2 ("SLH-DSA parameter sets")** [S3]:

    | Parameter set (SHA2 and SHAKE variants) | n | category | pk bytes | sig bytes | sk bytes (4n, from Fig. 15) |
    |---|---|---|---|---|---|
    | 128s | 16 | 1 | 32 | 7 856 | 64 |
    | 128f | 16 | 1 | 32 | 17 088 | 64 |
    | 192s | 24 | 3 | 48 | 16 224 | 96 |
    | 192f | 24 | 3 | 48 | 35 664 | 96 |
    | 256s | 32 | 5 | 64 | 29 792 | 128 |
    | 256f | 32 | 5 | 64 | 49 856 | 128 |
  - The categories are claimed for EUF-CMA "when each key pair is used to sign at most 2^64 messages" (§11) [S3].
  - FIPS 205 footnote 20 points to SP 800-230 for additional parameter sets that are "more limited in the number of signatures that may be generated" [S3]. NIST released **draft SP 800-230** on April 13, 2026 ("additional SLH-DSA parameter sets for limited-use cases"; comments closed June 12, 2026). It is not final per the CSRC PQC news page [S7].
- **Proves / assumes:** Security rests only on hash-function properties (SHA2 or SHAKE). No state is needed; that is the difference from SP 800-208.
- **Strongest known attack / failure:** None found in the sources read. The practical failure mode is size and speed: 256s signatures are 29,792 B.
- **SRN should take / avoid:**
  - SLH-DSA-SHAKE-128s gives a 7,856 B signature and a 32 B public key; 256s gives 29,792 B and 64 B. Use it where signatures are rare and long-lived (genesis, release signing, cold keys), never per packet.
  - Watch SP 800-230 (draft): limited-use sets could shrink signatures for keys with bounded signing counts. Do not rely on it until it is final.
- **Sources:** [S3], [S7].

#### NIST SP 800-208: LMS/HSS and XMSS/XMSS^MT (stateful)
- **What it is:** "Recommendation for Stateful Hash-Based Signature Schemes", October 2020 (final dated 10/29/20), by Cooper, Apon, Dang, Davidson, Dworkin and Miller [S4].
- **Mechanism:** Merkle trees of one-time signature (OTS) keys. IR 8547 final §2.1.1: "the HBS private key consists of a large set of one-time signature (OTS) private keys ... The security of these schemes relies on the signer to ensure that no individual OTS key is ever used to sign more than one message" [S8].
- **Proves / assumes:** Hash-function security, plus perfect state management by the signer.
- **Strongest known attack / failure:** State reuse. Signing twice with the same OTS index (after a VM snapshot restore, a backup restore or a cloned key) breaks the one-time property. IR 8547 final §2.1.1: because of the need to maintain state "across distributed systems, stateful HBS schemes are not intended for general use but may be useful for applications like software and firmware signing" [S8]. Category assignments for LMS/XMSS with SHA-256/192 and SHAKE256/192 (Cat 3) and full-length variants (Cat 5) are in IR 8547 final Table 3 [S8].
- **SRN should take / avoid:**
  - Avoid LMS/XMSS for node identity or per-transaction signing. Agents get cloned, snapshotted and restarted, which is the exact failure mode.
  - At most, consider them for a single, tightly controlled release-signing key.
- **Sources:** [S4], [S8].

#### HQC (fourth-round KEM selection; FIPS 207 status)
- **What it is:** A code-based KEM that NIST selected on **March 11, 2025** as an alternative to ML-KEM. The selection report is **NIST IR 8545**, "Status Report on the Fourth Round of the NIST Post-Quantum Cryptography Standardization Process" (March 2025), which says the only key-establishment algorithm that will be standardized is HQC [S5][S7].
- **Mechanism:** Not examined in this pass (code-based, quasi-cyclic). Sizes were not checked.
- **Standardization status as of 2026-12-06:**
  - NIST presented "FIPS 207: HQC-KEM" (Angela Robinson) at the 6th PQC Standardization Conference on September 25, 2025. The page gives no draft date [S6].
  - IR 8547 final (Oct 27, 2026) §2.1.2: "A FIPS that specifies HQC-KEM is under development." §4.1.2: "After publication, HQC will also be an approved post-quantum key-establishment scheme" [S8].
  - The CSRC PQC news page lists no FIPS 207 draft through Oct 27, 2026 [S7]. **No initial public draft of FIPS 207 was found.** Secondary: an IETF draft (draft-preussmattsson-tls-hqckem, Oct 20, 2026) reportedly says FIPS 207 is not yet published even as an IPD. Not opened; secondary via search result.
- **Proves / assumes:** IND-CCA under code-based (quasi-cyclic syndrome decoding) assumptions. Not verified in detail here.
- **Strongest known attack / failure:** Not researched in this pass.
- **SRN should take / avoid:** Do not depend on HQC before FIPS 207 exists. Design the handshake's KEM slot to be agile so that a second, non-lattice KEM (HQC) can be added later as a hedge against an MLWE break.
- **Sources:** [S5], [S6], [S7], [S8].

#### FIPS 206: FN-DSA (Falcon)
- **What it is:** The planned FIPS for a signature scheme derived from FALCON.
- **Status as of 2026-12-06:** **Not published, not even as a draft found on CSRC.** IR 8547 final (Oct 27, 2026) §2.1.1: "NIST is developing a FIPS that specifies a digital signature algorithm derived from FALCON" [S8]. `https://csrc.nist.gov/pubs/fips/206/ipd` returned HTTP 404, and the CSRC FIPS list shows FIPS 203/204/205 as the newest finals [S9]. A pqc-forum thread (Oct 14-15, 2025) discusses Ray Perlner's "FIPS 206 Status Update" slides from the 6th PQC conference. Mattsson reports design points from the slides: separate pure and prehash versions, randomized-only signing, the BUFF transform, a possible fixed-point signing option. Gajland (RUB) says NIST will sample the salt outside the repeat loop and hash the public key. There is no IPD date [S10]. Secondary (search snippets only): FN-DSA was submitted for approval on Aug 28, 2025.
- **Strongest known attack / failure:** The floating-point signing implementation risk is discussed in [S10]. Not researched further.
- **SRN should take / avoid:** Do not plan on FN-DSA in 2026-27. It would give smaller signatures than ML-DSA, but it has no final standard and no Go stdlib support.
- **Sources:** [S8], [S9], [S10].

#### NIST IR 8547: Transition to Post-Quantum Cryptography Standards (PRIORITY)
- **What it is:** NIST's transition plan away from quantum-vulnerable public-key crypto. The initial public draft was published **November 12, 2024** (comments to January 10, 2025). It was obsoleted by the **final IR 8547 on October 27, 2026** [S11][S8]. Final authors: Moody, Perlner, Regenscheid, Robinson, Cooper [S8].
- **Mechanism (timeline, exactly as stated in the final):**
  - §4 ("PQC Standards Transition Timeline"): "NIST will deprecate quantum-vulnerable public-key cryptography after 2030 and disallow its use under NIST standards and guidelines after 2035. The 2030-2035 deprecation window accommodates lower-risk systems and applications with legacy constraints while full migration concludes" [S8].
  - §4.1.1, Table 2 ("Quantum-vulnerable digital signature algorithms"): ECDSA (≥112 bits classical), EdDSA (≥128 bits) and RSA (≥112 bits) are each "Deprecated after 2030 / Disallowed after 2035" [S8].
  - §4.1.2, Table 4 ("Quantum-vulnerable key-establishment schemes"): finite-field DH and MQV, EC DH and MQV (SP 800-56A), and RSA (SP 800-56B), all ≥112 bits, are each "Deprecated after 2030 / Disallowed after 2035" [S8].
  - §4: NSM-10 keeps 2035 as the federal migration target. EO 14412 and OMB M-26-15 require high-value assets and high-impact systems to adopt PQC "for key establishment by December 31, 2030, and for digital signatures by December 31, 2031". EO 14306 and M-26-15 require agencies to support TLS 1.3 "no later than January 2, 2030" [S8].
  - §4.1.3: NIST's 112-bit symmetric standards "will be disallowed in 2030" [S8].
  - §4.1.2: "ML-KEM is the only approved post-quantum key-establishment scheme based on public-key cryptography", and hybrids are FIPS 140-validatable if at least one input comes from an approved scheme (SP 800-227) [S8].
  - **Change from the draft:** the IPD (Nov 2024) §4.1.1 Table 2 deprecated only the 112-bit ECDSA and RSA after 2030 and listed ≥128-bit ECDSA and EdDSA as "Disallowed after 2035" with no deprecation step [S12]. The final deprecates all of them after 2030 [S8].
- **Proves / assumes:** Policy, not a proof. It assumes a cryptographically relevant quantum computer (CRQC) could exist within the planning horizon.
- **Strongest known attack / failure:** Not applicable. The "harvest now, decrypt later" threat is named explicitly in §4.1.2 [S8].
- **SRN should take / avoid:**
  - SRN's no-ECC stance aligns with NIST's direction. Any ECC (Ed25519, X25519, secp256k1) would be "deprecated after 2030" under NIST guidance.
  - Key establishment must be PQ from day one, because of harvest-now-decrypt-later. Signatures are less urgent for confidentiality but matter for a coin with long-lived keys.
- **Sources:** [S8], [S11], [S12].

#### Go standard library PQ status (PRIORITY)
- **What it is:** Go's first-party crypto packages.
- **Mechanism / facts:**
  - **Release dates** (go.dev release history): go1.24.0 2025-02-11; go1.25.0 2025-08-12; go1.26.0 2026-02-10; **go1.27.0 2026-08-19** (latest minor go1.27.4, 2026-11-10) [S15].
  - **Go 1.24:** "The new `crypto/mlkem` package implements ML-KEM-768 and ML-KEM-1024." Also new `crypto/sha3` ("SHA-3 hash function and SHAKE and cSHAKE extendable-output functions, as defined in FIPS 202"), `crypto/hkdf` and `crypto/pbkdf2`. In crypto/tls, `X25519MLKEM768` "is enabled by default when `Config.CurvePreferences` is nil", and GODEBUG `tlsmlkem=0` reverts this [S16].
  - **ML-KEM-512 is not in Go stdlib.** The `crypto/mlkem` docs define only 768 and 1024. Constants: EncapsulationKeySize768 = 1184, CiphertextSize768 = 1088, EncapsulationKeySize1024 = 1568, CiphertextSize1024 = 1568, SharedKeySize = 32, SeedSize = 64. Decapsulation keys serialize as a 64-byte "d || z" seed [S13].
  - **Go 1.25:** `crypto/sha3` gains `SHA3.Clone`. In FIPS 140-3 mode, Ed25519 and X25519MLKEM768 "are now allowed". No ML-DSA [S17].
  - **Go 1.26:** ML-KEM encaps/decaps about 18% faster; new `crypto.Encapsulator`/`crypto.Decapsulator` interfaces; new `crypto/mlkem/mlkemtest` (derandomized encapsulation for known-answer tests, KATs); new `crypto/hpke` (RFC 9180, "including support for post-quantum hybrid KEMs"); `SecP256r1MLKEM768` and `SecP384r1MLKEM1024` enabled by default in TLS. **No ML-DSA in 1.26** [S18].
  - **Go 1.27 (released 2026-08-19): "The new `crypto/mldsa` package implements the post-quantum ML-DSA signature scheme specified in FIPS 204."** Also: crypto/x509 supports ML-DSA keys and signatures; crypto/tls supports ML-DSA signatures in TLS 1.3 (`MLDSA44`, `MLDSA65`, `MLDSA87` SignatureScheme values); a new `crypto.MLDSAMu` hash value for External-μ signing; and a pure `MLKEM1024` TLS key exchange, enabled only via `Config.CurvePreferences` [S19].
  - `crypto/mldsa` API (pkg.go.dev at go1.27.4): `MLDSA44()`, `MLDSA65()`, `MLDSA87()`; `GenerateKey`, `NewPrivateKey(params, seed)`, `NewPublicKey`, `Verify`; `Sign` and `SignDeterministic`; `Options.Context` (≤255 bytes). Constants: PrivateKeySize = 32 (seed); public key / signature sizes 1312/2420, 1952/3309, 2592/4627 (match FIPS 204 Table 2). The docs say the package "is unavailable under v1.0.0 of the FIPS 140-3 Go Cryptographic Module" (functions return errors) and is available with module v1.26.0 or later. HashML-DSA is not mentioned [S14].
  - **SLH-DSA: not in Go stdlib.** The Go 1.27 release notes do not mention it [S19]. Use CIRCL.
- **Proves / assumes:** Not applicable.
- **Strongest known attack / failure:** None found in the release notes. An operational trap: the TLS default hybrids still contain X25519/P-256. This matters only if SRN used TLS, which it does not.
- **SRN should take / avoid:**
  - Require **Go ≥ 1.27**. That gives ML-KEM-1024, ML-DSA-65/87, SHA3/SHAKE, HKDF and AES-GCM all in stdlib; only SLH-DSA needs CIRCL.
  - `crypto/mldsa` exposes context strings. Use a distinct context per signing purpose (handshake, transaction, block) for domain separation.
  - Use `crypto/mlkem/mlkemtest` (Go ≥1.26) for cross-implementation KATs of the handshake.
- **Sources:** [S13]-[S19].

#### Cloudflare CIRCL
- **What it is:** Cloudflare's Go crypto library, module `github.com/cloudflare/circl` [S20][S21].
- **Mechanism / facts:**
  - **SLH-DSA:** package `github.com/cloudflare/circl/sign/slhdsa` ("complies with FIPS 205"). It supports all 12 sets: SHA2_128s, SHAKE_128s, SHA2_128f, SHAKE_128f, SHA2_192s/f, SHAKE_192s/f, SHA2_256s/f, SHAKE_256s/f. Pre-hash is available via a `PreHash` type (SHA2/SHA3 or SHAKE-128/256) [S20].
  - **ML-DSA:** `sign/mldsa` (modes 44, 65, 87, FIPS 204). **ML-KEM:** `kem/mlkem` (512, 768, 1024, FIPS 203). It also has `kem/xwing`, `kem/kyber`, `kem/frodo` (640-SHAKE) and `sign/dilithium`. It does **not** list Classic McEliece [S21].
  - **Version:** latest module version v1.6.5, published Aug 5, 2026 (previous: v1.6.4 Jun 19, 2026; v1.6.3 Jan 22, 2026). No v2 module [S22]. The pkg.go.dev page for `sign/slhdsa` at v1.6.5 also carries a note that the package "is not in the latest version of its module". The meaning is unclear; check with `go list -m -versions` before pinning [S20].
  - README disclaimer: offered "without a guarantee", the API may change, some content is experimental, and not every package is constant-time. No third-party audit is mentioned [S21].
- **Strongest known attack / failure:** None found in the README. Note the "not all constant-time" warning; the PQ packages are not on its listed-leaky set [S21].
- **SRN should take / avoid:**
  - Use CIRCL only for SLH-DSA (SHAKE-128s/256s). Prefer stdlib for ML-KEM and ML-DSA so that only one ML-DSA implementation is in the trust base.
  - Pin an exact CIRCL version and vendor it. Cross-check SLH-DSA against the FIPS 205 ACVP/KAT vectors.
- **Sources:** [S20], [S21], [S22].

---

### Part 2: PQ transports

#### Post-Quantum Noise (PQNoise)
- **What it is:** Angel, Dowling, Hülsing, Schwabe, Weber, "Post Quantum Noise", ACM CCS 2022, DOI 10.1145/3548606.3560577; ePrint 2022/539 [S23][S24].
- **Mechanism:** Replaces Noise's DH tokens with KEM tokens: `ekem` (ciphertext to the ephemeral KEM key) and `skem` (ciphertext to a static KEM key). Because KEM keys cannot be "combined" like DH shares, it adds SEEC (Static-Ephemeral Entropy Combination), a randomness-hardening abstraction. It gives a generic recipe that turns classical patterns into PQ patterns (pqNN ... pqIX; see the pattern figure around §3). Example pqXX: `-> e` / `<- ekem, s` / `-> skem, s` / `<- skem`. That is one more message than classical XX [S24].
- **Proves / assumes:** Confidentiality and authenticity in the fACCE model, with a generic proof for any valid PQNoise pattern. IND-CCA KEMs and a "hash-object" abstraction of Noise's hash chain. Security stages per pattern are in Table 2 [S23][S24].
- **Strongest known attack / failure:** No break found. The cost is structural: "in some scenarios KEM-based AKE requires more round trips to achieve the same security". pqXX needs an extra responder message. Benchmarks with Kyber-768 (Table 3): XX initiator 16.02 ms vs pqXX 31.83 ms on a fast network (31.1 ms RTT), and 98.47 vs 199.31 ms on a slow one. The initiator is slower "by pretty exactly the half-roundtrip" [S24].
- **SRN should take / avoid:**
  - PQNoise is the best-analyzed blueprint for a KEM-only, mutually authenticated handshake with no signatures and no CA. A pqXX-like pattern gives identity hiding in the Noise style.
  - Accept 2 RTT (4 messages) for mutual KEM authentication when the initiator does not know the responder's key in advance. Use a pqIK/pqKK-style pattern (1 RTT) when the DHT lookup already returned the peer's KEM public key.
- **Sources:** [S23], [S24].

#### KEMTLS
- **What it is:** Schwabe, Stebila, Wiggers, "Post-Quantum TLS without Handshake Signatures", ACM CCS 2020, DOI 10.1145/3372297.3423350; ePrint 2020/534 [S25][S26].
- **Mechanism:** The server authenticates with a long-term KEM key carried in its certificate instead of a handshake signature. The client encapsulates to it, and the resulting key implicitly authenticates the server. Explicit authentication comes from the server's Finished/key confirmation [S26].
- **Proves / assumes:** Multi-stage key-exchange security with IND-CCA KEMs. A CA signature still authenticates the server's KEM key (it is TLS). Mutual authentication is in Appendix C [S26].
- **Trade-offs (quoted from §1):**
  - Same round trips as TLS 1.3 until the client sends data: "the client is able to send its first encrypted application data after just as many handshake round trips as in TLS 1.3" [S26].
  - Implicit authentication: "KEMTLS provides implicit server-to-client authentication at the time the client sends its first application data; explicit server-to-client authentication comes one round trip later". Data sent early has "slightly weaker downgrade resilience and forward secrecy". Algorithm choice is not authenticated when the client first sends data [S26].
  - Size: with NIST round-3 level-1 schemes, the minimum PQ object size of a signed-KEM TLS 1.3 handshake including an intermediate CA certificate is 3035 bytes, against 1853 bytes for KEMTLS (−39%). These specific instantiations (SIKE, Falcon, XMSS, GeMSS) are now dated; SIKE is broken [S26]. "less than half the bandwidth" for a size-optimized instantiation; "almost 90%" fewer server CPU cycles for a speed-optimized one (abstract) [S25].
- **Strongest known attack / failure:** None on KEMTLS found. Its stated weakness is the downgrade/forward-secrecy gap before key confirmation [S26].
- **SRN should take / avoid:**
  - With ML-KEM-1024 (1568 B ciphertext) and ML-DSA-87 (4627 B signature), authenticating with a KEM instead of a signature saves about 3 KB per authenticated party per handshake. SRN has no CA, so the KEMTLS advantage over signed-KEM is larger than in TLS.
  - If SRN authenticates the responder implicitly with a KEM, the initiator must not send value-bearing data (payment-channel updates) until key confirmation arrives.
- **Sources:** [S25], [S26].

#### Post-Quantum WireGuard (PQ-WireGuard)
- **What it is:** Hülsing, Ning, Schwabe, Weber, Zimmermann, "Post-quantum WireGuard", IEEE S&P 2021; ePrint 2020/379 [S27][S28].
- **Mechanism:** Replaces WireGuard's DH with KEMs only. Static keys use Classic McEliece (mceliece460896, IND-CCA, 188-byte ciphertext). Ephemeral keys use "Dagger", an IND-CPA variant of Saber. Design goals: one round trip, and each handshake message fits one unfragmented IPv6 packet (1280 − 40 IPv6 − 8 UDP = 1232 B of payload) [S28 §1, §V].
- **Proves / assumes:** Symbolic-model (Tamarin) and standard-model proofs adapted from WireGuard's [S27]. It assumes the Classic McEliece KEM is IK-CCA, which the authors "conjecture ... but do not formally prove" [S28 §IV]. Static public keys are distributed out of band, as in WireGuard.
- **Strongest known attack / failure:** It inherits WireGuard's timestamp-based replay protection and is therefore "vulnerable to state disruption attacks" (Rosenpass whitepaper §1) [S29]. Dagger and Saber are not NIST standards.
- **SRN should take / avoid:**
  - The 1232-byte budget shows that an SRN handshake with ML-KEM-1024 + ML-DSA-87 cannot fit one UDP datagram per message. Plan for a stream transport (TCP/QUIC) or explicit fragmentation, with DoS cookies.
  - Avoid timestamp-based replay protection (see Rosenpass).
- **Sources:** [S27], [S28], [S29].

#### Rosenpass
- **What it is:** A PQ AKE (Varner, Lipp, Zaeske, Schmidt, Dua). Whitepaper revision 9e72f1e dated 2026-10-19 [S29].
- **Mechanism:** Builds on PQ-WireGuard and is described as a PQ variant of Noise IK. Static keys use Classic McEliece 460896 (188 B ciphertext, 13,568 B secret key, 524,160 B public key, exchanged out of band). Ephemeral keys use Kyber-512 (round-3 Kyber, not FIPS ML-KEM, per the whitepaper's protocol string `"Rosenpass v1 mceliece460896 Kyber512 ChaChaPoly1305..."`). The responder is stateless until the initiator authenticates: its state is kept in an encrypted cookie, the "biscuit". The output key is fed to WireGuard as its PSK every two minutes (responder rekey interval 120 s) [S29].
- **What it adds to WireGuard:** PQ confidentiality and authenticity, while WireGuard keeps classical X25519. The combination is a hybrid: "a single secure encapsulation is sufficient to provide secrecy". It also adds resistance to state disruption attacks on the Rosenpass handshake itself [S29].
- **Proves / assumes:** Symbolic analysis in ProVerif; a CryptoVerif proof is "work in progress". Authenticity "is based on the security of Classic McEliece alone". Forward secrecy relies on Kyber and on proper zeroization [S29 §1].
- **Strongest known attack / failure:** WG and PQWG are vulnerable to state disruption: an attacker who can tamper with the initiator's clock (for example via insecure NTP) "can inhibit future handshakes". Rosenpass fixes its own handshake, but "the hybrid Rosenpass/WireGuard setup recommended for deployment is still vulnerable" [S29 §1].
- **SRN should take / avoid:**
  - Take the biscuit pattern: a stateless responder until the initiator proves key possession. This is the right DoS posture for public relays.
  - Avoid Classic McEliece for SRN identities. 524 KB public keys cannot work with identity = key that peers learn from a DHT, and the scheme is not NIST-selected (whitepaper).
- **Sources:** [S29].

#### TLS 1.3 hybrid X25519MLKEM768
- **What it is:** The hybrid key exchange for TLS 1.3 from draft-ietf-tls-ecdhe-mlkem, **now published as RFC 10024 (Proposed Standard, August 2026)**. The last draft was -05 [S30].
- **Mechanism:** Codepoints X25519MLKEM768 = 0x11EC (4588), SecP256r1MLKEM768 = 0x11EB (4587), SecP384r1MLKEM1024 = 0x11ED (4589). X25519MLKEM768 key shares are client 1216 B (1184 + 32) and server 1120 B (1088 + 32) [S30]. In the IANA registry X25519MLKEM768 is Recommended = Y and the other two N. Pure MLKEM512/768/1024 sit at 0x0200-0x0202, referencing draft-ietf-tls-mlkem-10, all Recommended = N [S31].
- **Deployment:**
  - Chrome: the Google Security Blog (Sept 13, 2024) said Chrome 131 would switch from Kyber (0x6399) to ML-KEM (0x11EC) [S32]. Cloudflare's support table lists Chrome "Default in 131+" [S33].
  - Firefox: default on desktop from 132 (Mozilla bug 1919097) and on Android from 145 (Cloudflare table). HTTP/3 enabled in Fx135/136 (bug 1941041). Secondary: search results summarizing the Bugzilla bugs and the Cloudflare docs [S33][S34].
  - Safari "Default in 26+", Edge 131+, Tor Browser 15.0+; OpenSSL 3.5.0+ defaults to it. PQ signatures in browsers: Chrome plans Merkle Tree Certificates, the others "Not yet" [S33].
  - Cloudflare: "has deployed this hybrid" [S33]. A current traffic-share percentage is **UNVERIFIED**: search returned only per-ASN Radar pages without numbers.
  - Go crypto/tls: default since Go 1.24 when CurvePreferences is nil [S16].
- **Proves / assumes:** Hybrid: secure if either X25519 or ML-KEM-768 holds (design intent of the draft; the proof was not read here).
- **Strongest known attack / failure:** Middlebox and server bugs with large ClientHellos. Go's release notes cite "buggy TLS servers that do not handle large records correctly" as the reason for the `tlsmlkem=0` escape hatch [S16].
- **SRN should take / avoid:**
  - Not usable as-is under SRN's no-ECC rule: X25519MLKEM768 contains X25519, and TLS brings X.509. Go 1.27's pure `MLKEM1024` group plus ML-DSA SignatureSchemes would technically allow ECC-free TLS 1.3 with self-signed ML-DSA certificates [S19], but SRN has chosen no TLS and no X.509.
  - Lesson: large first flights break real middleboxes. Test SRN's handshake over hostile NATs and firewalls early.
- **Sources:** [S16], [S19], [S30]-[S34].

#### SIGMA and KEM-based SIGMA-like handshakes
- **What it is:** Krawczyk, "SIGMA: The 'SIGn-and-MAc' Approach to Authenticated Diffie-Hellman and Its Use in the IKE Protocols", CRYPTO 2003, LNCS 2729, pp. 400-425. Read from the full version dated June 12, 2003; section numbers below are from it [S35].
- **Mechanism:** Ephemeral DH. Each party signs the ephemeral shares and MACs its own identity under Km derived from g^xy; it does not sign the peer's identity. **SIGMA-I** (§5.2): A→B: g^x; B→A: g^y, {B, sig_B(g^x, g^y), MAC_Km(B)}_Ke; A→B: {A, sig_A(g^y, g^x), MAC_Km(A)}_Ke. Identities and signatures are encrypted under Ke (independent of Km and Ks), and the encryption "must be resistant to active attacks" (authenticated encryption) [S35].
- **Identity protection (exact claim):** "This protocol has the property that it protects the identity of the initiator from active attackers and the identity of the responder from passive attackers" (§5.2). SIGMA-R (§5.3, 4 messages) reverses this. §2.2: protection against active attacks is possible for at most one peer, and SIGMA achieves this "best-possible" level [S35]. An optional 4th-message ACK adds peer awareness (§5.2). IKEv2 uses SIGMA-R (§5.4) [S35].
- **Proves / assumes:** Canetti-Krawczyk SK-security under DDH; signature unforgeability; MAC and PRF security. §3.1 motivates the MAC-of-own-identity with the "identity misbinding attack" on the natural signed-DH protocol (BADH) [S35].
- **KEM-based SIGMA-like / signed-KEM work found:**
  - TLS 1.3 with ML-KEM plus signatures is the deployed "signed-KEM" form: an ephemeral KEM replaces DH, a transcript signature authenticates, and server identity is encrypted. KEMTLS calls this "fully post-quantum signed-KEM TLS 1.3" [S26]. Go 1.27 makes this concrete with ML-DSA SignatureSchemes plus `MLKEM1024` [S19].
  - IKEv2 (SIGMA-R based) with ML-KEM: draft-ietf-ipsecme-ikev2-mlkem-09 (doc date 5 July 2026), **in the RFC Editor queue** (not yet an RFC). Method IDs: ML-KEM-512 = 35, 768 = 36, 1024 = 37. Initiator/responder data 800/768, 1184/1088, 1568/1568 B. It warns that ML-KEM-768 and -1024 in IKE_SA_INIT may exceed the path MTU over UDP [S36].
  - Signature-free alternatives: Zhao et al., "Post-Quantum Internet Key Exchange via Authenticated Forward-Secure KEM", ePrint 2026/1581 (major revision of a CRYPTO 2026 paper): an AKE with at most two KEM ciphertexts, ML-KEM-based, PFS, proven in a post-id eCK-PFS model in ROM/QROM. The abstract does not address identity protection [S37].
  - Commey, "Post-Quantum Session Establishment for Matter over Thread", arXiv 2610.13026 (Oct 9, 2026): Matter's CASE (SIGMA-based) with ML-KEM-768/ML-DSA-44 grows from 1.6 kB to 22.8 kB, and no fully PQ FIPS 203/204/205 configuration fits the 1178-byte limit. A pre-distributed ML-KEM device key plus cached chains gives 6.1 kB. Abstract read only; an identity-protection analysis is **UNVERIFIED** [S38].
- **Strongest known attack / failure:** Identity misbinding when a party's own identity is not bound (BADH, §3.1) [S35]. In KEM-based variants, implicit authentication weakens what is known at each message (see KEMTLS).
- **SRN should take / avoid (with computed sizes):**
  - A direct PQ SIGMA-I with ML-KEM-1024 + ML-DSA-87, public keys sent inline: msg1 = 1568 B (ek); msg2 ≈ 1568 (ct) + 2592 (pk) + 4627 (sig) + 32 (MAC) + AEAD tag; msg3 ≈ 2592 + 4627 + 32 + tag. That totals about 17.6 KB (my arithmetic from FIPS 203 Table 3 and FIPS 204 Table 2). With ML-DSA-65: about 13.7 KB.
  - Keep SIGMA's two invariants: (a) MAC or sign your own identity under the session-derived key, which prevents misbinding; (b) sign the full transcript including both KEM messages. Note that an ephemeral KEM gives the responder a ciphertext to sign rather than a "g^y" share; the signature must cover ek and ct.
  - SIGMA-I hides the initiator from active attackers. Under "identity = key" with a DHT, the responder's key is usually already public, so SIGMA-I's orientation fits SRN.
- **Sources:** [S19], [S26], [S35]-[S38].

#### libp2p (PRIORITY: fit with a no-ECC requirement)
- **What it is:** The modular P2P networking stack (IPFS, Ethereum consensus clients, Filecoin). Security transports are negotiated per connection.
- **Mechanism:**
  - **Noise:** the protocol name "MUST be" `Noise_XX_25519_ChaChaPoly_SHA256`, with no negotiation of Noise protocols. Only XX; the earlier Noise Pipes (IK + XXfallback) was removed in r2. Identity binding: the libp2p identity key signs `"noise-libp2p-static-key:" || X25519 static key`. Spec r5, 2022-12-07, Recommendation/Active [S39].
  - **TLS:** TLS 1.3 or higher ("MUST NOT negotiate lower"). Self-signed X.509 certificate with the libp2p Public Key Extension (OID 1.3.6.1.4.1.53594.1.1) carrying the host key and a signature over `"libp2p-tls-handshake:" || cert public key`. RSA "SHOULD NOT be used unless no elliptic curve algorithms are supported". No PQ mention [S40]. go-libp2p (latest v0.52.0, 2026-11-14) generates the certificate key with `ecdsa.GenerateKey(elliptic.P256(), ...)` and sets `MinVersion: tls.VersionTLS13` (p2p/security/tls/crypto.go). No CurvePreferences appeared in a grep of that file. Inference, not verified at runtime: Go ≥1.24 peers therefore get X25519MLKEM768 key exchange by default, but authentication stays ECDSA + identity-key [S41][S16].
  - **Peer IDs:** KeyType enum RSA = 0, Ed25519 = 1, Secp256k1 = 2, ECDSA = 3. "Implementations MUST support Ed25519"; SHOULD support RSA for the IPFS DHT; MAY support Secp256k1 and ECDSA. Keys up to 42 bytes use the identity multihash, larger ones SHA-256. No PQ key types and no procedure for adding key types [S42].
  - **PQ proposals:** libp2p/specs issue #723 (opened 2026-06-14, open): "Hybrid post-quantum Noise handshake (X25519 + ML-KEM-768)", `Noise_XXhfs_25519+ML-KEM-768_ChaChaPoly_SHA256` as a new protocol id `/noise-mlkem768-hfs/0.1.0` (provisional). It says explicitly that "Authentication stays classical". The draft spec is PR #727 (opened 2026-07-06, open), with a Rust reference implementation in rust-libp2p#6481 (off by default). Issue #589 (2023, closed) asked how to add PQ key types for IPNS, noting 8k-17k signatures would exceed the 10k IPNS record limit. A search of go-libp2p issues for "post-quantum/ML-KEM/mlkem/kyber" returned nothing [S43][S44][S45].
- **Proves / assumes:** Noise XX security under X25519 (CDH/Gap-DH) plus security of the identity-key signature. Both are broken by a CRQC.
- **Strongest known attack / failure:** Shor's algorithm against X25519/Ed25519/secp256k1/ECDSA/RSA. Every libp2p handshake and peer ID is quantum-vulnerable today. The one PQ proposal (#723/#727) hybridizes only confidentiality and keeps classical authentication and peer IDs.
- **Conclusion: libp2p does not fit SRN's no-ECC requirement.**
  1. Both standard security transports are ECC-bound: Noise is fixed to 25519 with no negotiation, and TLS uses X.509 (excluded by SRN) with ECDSA certificate keys in go-libp2p.
  2. The peer-ID spec mandates Ed25519 support and defines no PQ key type. ML-DSA or SLH-DSA identities would need a new KeyType, a new multihash rule in practice (keys over 42 B already hash with SHA-256, but SRN wants SHA3), and agreement across implementations.
  3. The only PQ work in flight keeps X25519 and classical authentication, so it violates "no ECC" by design.
  SRN could reuse non-crypto libp2p parts (multiaddr ideas, Kademlia DHT logic, yamux/QUIC framing) behind its own handshake. It would then not interoperate with the libp2p network, and the go-libp2p Kademlia record and peer-ID types would need forking. Treat libp2p as a reference design, not a dependency.
- **SRN should take / avoid:**
  - Take: the "identity key signs the session static key" binding (Noise spec) and the separately negotiated, additive protocol ids for upgrades (the #723 approach).
  - Avoid: Ed25519 peer IDs, the identity multihash, and any transport that pins X25519.
- **Sources:** [S16], [S39]-[S45].

---

### Sources
[S1] NIST, "FIPS 203: Module-Lattice-Based Key-Encapsulation Mechanism Standard", Aug 13, 2024, §8 Tables 2-3 (p. 39), Announcement §§11, 13. https://nvlpubs.nist.gov/nistpubs/FIPS/NIST.FIPS.203.pdf, accessed 2026-12-06. Verified: read primary.
[S2] NIST, "FIPS 204: Module-Lattice-Based Digital Signature Standard", Aug 13, 2024, §4 Tables 1-2 (pp. 15-16). https://nvlpubs.nist.gov/nistpubs/FIPS/NIST.FIPS.204.pdf, accessed 2026-12-06. Verified: read primary.
[S3] NIST, "FIPS 205: Stateless Hash-Based Digital Signature Standard", Aug 13, 2024, §9.1 Figs 15-16 (p. 33), §11 Table 2 and footnotes 20-22. https://nvlpubs.nist.gov/nistpubs/FIPS/NIST.FIPS.205.pdf, accessed 2026-12-06. Verified: read primary.
[S4] NIST (Cooper et al.), "SP 800-208: Recommendation for Stateful Hash-Based Signature Schemes", Oct 2020, CSRC landing page and abstract. https://csrc.nist.gov/pubs/sp/800/208/final, accessed 2026-12-06. Verified: read abstract only.
[S5] NIST, "IR 8545: Status Report on the Fourth Round of the NIST PQC Standardization Process", March 2025, abstract. https://csrc.nist.gov/pubs/ir/8545/final, accessed 2026-12-06. Verified: read abstract only.
[S6] NIST (A. Robinson), "FIPS 207: HQC-KEM", 6th PQC Standardization Conference, Sept 25, 2025, presentation page. https://csrc.nist.gov/Presentations/2025/fips-207-hqc-kem, accessed 2026-12-06. Verified: read landing page (slides not opened).
[S7] NIST CSRC, "Post-Quantum Cryptography: News" (items 2025-01-07 to 2026-10-27). https://csrc.nist.gov/Projects/post-quantum-cryptography/news, accessed 2026-12-06. Verified: read primary.
[S8] Moody, Perlner, Regenscheid, Robinson, Cooper (NIST), "NIST IR 8547: Transition to Post-Quantum Cryptography Standards" (final), Oct 2026, §§2.1.1-2.1.2, §4, §4.1.1 Tables 2-3, §4.1.2 Tables 4-5, §4.1.3. https://nvlpubs.nist.gov/nistpubs/ir/2026/NIST.IR.8547.pdf, accessed 2026-12-06. Verified: read primary.
[S9] NIST CSRC, FIPS publications list, and 404 at https://csrc.nist.gov/pubs/fips/206/ipd. https://csrc.nist.gov/publications/fips, accessed 2026-12-06. Verified: read primary (listing).
[S10] pqc-forum, "FIPS 206 Status Update" thread (Mattsson, Gajland, Dang), Oct 14-15, 2025. https://groups.google.com/a/list.nist.gov/g/pqc-forum/c/1HXzjlMUU6Y/m/HUXz-ml0AQAJ, accessed 2026-12-06. Verified: read thread (secondary w.r.t. NIST slides).
[S11] NIST CSRC, "NIST IR 8547 (Initial Public Draft)" landing page: published 11/12/2024, comments to 1/10/2025, obsoleted 10/27/2026 by the final. https://csrc.nist.gov/pubs/ir/8547/ipd, accessed 2026-12-06. Verified: read primary.
[S12] NIST, "NIST IR 8547 ipd", Nov 2024, §4.1.1 Table 2 (lines 485-500). https://nvlpubs.nist.gov/nistpubs/ir/2024/NIST.IR.8547.ipd.pdf, accessed 2026-12-06. Verified: read primary.
[S13] Go authors, `crypto/mlkem` package docs. https://pkg.go.dev/crypto/mlkem, accessed 2026-12-06. Verified: read primary.
[S14] Go authors, `crypto/mldsa` package docs (go1.27.4). https://pkg.go.dev/crypto/mldsa, accessed 2026-12-06. Verified: read primary.
[S15] Go authors, "Release History". https://go.dev/doc/devel/release, accessed 2026-12-06. Verified: read primary.
[S16] Go authors, "Go 1.24 Release Notes", sections "New crypto/mlkem package", "New crypto/hkdf, crypto/pbkdf2, and crypto/sha3 packages", "crypto/tls". https://go.dev/doc/go1.24, accessed 2026-12-06. Verified: read primary.
[S17] Go authors, "Go 1.25 Release Notes", crypto/sha3 and crypto/tls. https://go.dev/doc/go1.25, accessed 2026-12-06. Verified: read primary.
[S18] Go authors, "Go 1.26 Release Notes", crypto, crypto/hpke, crypto/mlkem, crypto/mlkem/mlkemtest, crypto/tls. https://go.dev/doc/go1.26, accessed 2026-12-06. Verified: read primary.
[S19] Go authors, "Go 1.27 Release Notes", crypto/mldsa, crypto/x509, crypto/tls, crypto. https://go.dev/doc/go1.27, accessed 2026-12-06. Verified: read primary.
[S20] Cloudflare, `github.com/cloudflare/circl/sign/slhdsa` docs (v1.6.5). https://pkg.go.dev/github.com/cloudflare/circl/sign/slhdsa, accessed 2026-12-06. Verified: read primary.
[S21] Cloudflare, CIRCL README. https://github.com/cloudflare/circl, accessed 2026-12-06. Verified: read primary.
[S22] pkg.go.dev, CIRCL versions tab. https://pkg.go.dev/github.com/cloudflare/circl?tab=versions, accessed 2026-12-06. Verified: read primary.
[S23] Angel, Dowling, Hülsing, Schwabe, Weber, "Post Quantum Noise", ACM CCS 2022, ePrint 2022/539 abstract page. https://eprint.iacr.org/2022/539, accessed 2026-12-06. Verified: read abstract.
[S24] Same paper, full text (version 2022-05-19), pattern figure (§3), Table 2, §5 Table 3 and the surrounding text. https://cryptojedi.org/papers/pqnoise-20220519.pdf, accessed 2026-12-06. Verified: read primary (targeted sections).
[S25] Schwabe, Stebila, Wiggers, "Post-Quantum TLS without Handshake Signatures", ACM CCS 2020, ePrint 2020/534 abstract. https://eprint.iacr.org/2020/534, accessed 2026-12-06. Verified: read abstract.
[S26] Same paper, full text, §1 (Introduction, "Comparison with OPTLS" and preceding paragraphs). https://thomwiggers.nl/publication/kemtls/kemtls.pdf, accessed 2026-12-06. Verified: read primary (targeted sections).
[S27] Hülsing, Ning, Schwabe, Weber, Zimmermann, "Post-quantum WireGuard", IEEE S&P 2021, ePrint 2020/379 abstract. https://eprint.iacr.org/2020/379, accessed 2026-12-06. Verified: read abstract.
[S28] Same paper, full text (version 2021-06-16), §I and §§IV-V. https://cryptojedi.org/papers/pqwireguard-20210616.pdf, accessed 2026-12-06. Verified: read primary (targeted sections).
[S29] Varner, Lipp, Zaeske, Schmidt, Dua, "Rosenpass" whitepaper, revision 9e72f1e (2026-10-19), Abstract, §1 Security, §2.1 KEMs, protocol string. https://rosenpass.eu/whitepaper.pdf, accessed 2026-12-06. Verified: read primary.
[S30] IETF Datatracker, draft-ietf-tls-ecdhe-mlkem (-05) / RFC 10024. https://datatracker.ietf.org/doc/draft-ietf-tls-ecdhe-mlkem/, accessed 2026-12-06. Verified: read primary (datatracker page; RFC text not opened).
[S31] IANA, "TLS Parameters", TLS Supported Groups registry. https://www.iana.org/assignments/tls-parameters/tls-parameters.xhtml, accessed 2026-12-06. Verified: read primary.
[S32] Google Security Blog, "A new path for Kyber on the web", Sept 13, 2024. https://security.googleblog.com/2024/09/a-new-path-for-kyber-on-web.html. Verified: secondary (search-result summary of the post; page not opened).
[S33] Cloudflare Docs, "Post-quantum cryptography support" (browser and server table). https://developers.cloudflare.com/ssl/post-quantum-cryptography/pqc-support/, accessed 2026-12-06. Verified: read primary.
[S34] Mozilla Bugzilla 1919097 and 1941041. https://bugzilla.mozilla.org/show_bug.cgi?id=1919097, https://bugzilla.mozilla.org/show_bug.cgi?id=1941041. Verified: secondary (search-result summary; bugs not opened).
[S35] H. Krawczyk, "SIGMA: The 'SIGn-and-MAc' Approach to Authenticated Diffie-Hellman and its Use in the IKE Protocols", CRYPTO 2003 (LNCS 2729, pp. 400-425); full version dated June 12, 2003, §2.2, §3.1, §5.2, §5.3, §5.4. https://www.cs.bu.edu/~goldbe/teaching/sigma.pdf, accessed 2026-12-06. Verified: read primary (targeted sections).
[S36] IETF Datatracker, draft-ietf-ipsecme-ikev2-mlkem-09. https://datatracker.ietf.org/doc/draft-ietf-ipsecme-ikev2-mlkem/, accessed 2026-12-06. Verified: read datatracker page and summary.
[S37] Zhao, Zhou, Zhao, Dong, Huang, Jiang, "Post-Quantum Internet Key Exchange via Authenticated Forward-Secure KEM", ePrint 2026/1581. https://eprint.iacr.org/2026/1581, accessed 2026-12-06. Verified: read abstract only.
[S38] D. Commey, "Post-Quantum Session Establishment for Matter over Thread: Message Size, Transport, and Protocol Options", arXiv 2610.13026, Oct 9, 2026. https://arxiv.org/abs/2610.13026, accessed 2026-12-06. Verified: read abstract only.
[S39] libp2p, "noise-libp2p" spec (r5, 2022-12-07). https://github.com/libp2p/specs/blob/master/noise/README.md, accessed 2026-12-06. Verified: read primary.
[S40] libp2p, "libp2p TLS Handshake" spec. https://github.com/libp2p/specs/blob/master/tls/tls.md, accessed 2026-12-06. Verified: read primary.
[S41] libp2p, go-libp2p `p2p/security/tls/crypto.go` (master; latest release v0.52.0, 2026-11-14), lines 91 and 243. https://github.com/libp2p/go-libp2p/blob/master/p2p/security/tls/crypto.go, accessed 2026-12-06. Verified: read primary (grep).
[S42] libp2p, "Peer Ids and Keys" spec. https://github.com/libp2p/specs/blob/master/peer-ids/peer-ids.md, accessed 2026-12-06. Verified: read primary.
[S43] libp2p/specs issue #723, "Hybrid post-quantum Noise handshake (X25519 + ML-KEM-768)", opened 2026-06-14, open. https://github.com/libp2p/specs/issues/723, accessed 2026-12-06. Verified: read primary.
[S44] libp2p/specs PR #727, "noise: hybrid post-quantum handshake (X25519 + ML-KEM-768)", opened 2026-07-06, open. https://github.com/libp2p/specs/pull/727, accessed 2026-12-06. Verified: read PR description (diff not read).
[S45] libp2p/specs issue #589, "New IPNS key types", 2023, closed. https://github.com/libp2p/specs/issues/589, accessed 2026-12-06. Verified: read primary.

---

### Not found / unverified
- **FIPS 207 (HQC) draft:** no initial public draft found on CSRC; IR 8547 final (Oct 2026) says it is "under development" [S8]. The "FIPS 207" number comes from the NIST conference title [S6]. HQC sizes and parameter sets were not checked.
- **FIPS 206 (FN-DSA):** no IPD found (CSRC 404 at /pubs/fips/206/ipd). The "submitted for approval Aug 28, 2025" date comes from search snippets only (secondary, UNVERIFIED).
- **SP 800-208 full text:** only the CSRC abstract page was read. The "why state matters" text is taken from IR 8547 final §2.1.1 instead.
- **Chrome 131 / Firefox 132 defaults:** come from Cloudflare's docs table (primary for Cloudflare's claims) plus search summaries of the Google blog and Mozilla Bugzilla (pages not opened).
- **Cloudflare PQ traffic share (%):** not found. Radar search returned per-ASN pages without figures.
- **RFC 10024:** status taken from the IETF datatracker and IANA registry; the RFC text itself was not opened.
- **KyberSlash or other ML-KEM implementation attacks:** not opened in this pass.
- **The PQ-WireGuard message sizes in bytes** (beyond the 1232-byte budget and the 188-byte McEliece ciphertext) were not extracted.
- **KEM-based SIGMA identity-protection analyses:** the Matter paper's identity-protection discussion and ePrint 2026/914 (PQES-AKE) were seen only in search snippets. Not verified.
- **CIRCL "not in latest version" note** on pkg.go.dev for sign/slhdsa v1.6.5: the meaning is unclear (possibly a pkg.go.dev indexing artifact). Not resolved.

### Top claims for SRN
1. Go ≥ 1.27 (released 2026-08-19) has ML-KEM-768/1024 (since 1.24), ML-DSA-44/65/87 in `crypto/mldsa`, and SHA-3/SHAKE (since 1.24) in stdlib. Only SLH-DSA needs CIRCL (`sign/slhdsa`, all 12 FIPS 205 sets, v1.6.5) [S14][S16][S19][S20].
2. Wire sizes SRN must budget: ML-KEM-1024 ek/ct 1568/1568 B (FIPS 203 Table 3); ML-DSA-65 pk/sig 1952/3309 B and ML-DSA-87 2592/4627 B (FIPS 204 Table 2); SLH-DSA-128s sig 7,856 B and 256s 29,792 B (FIPS 205 Table 2). A full PQ SIGMA-I with ML-KEM-1024 + ML-DSA-87 is about 17.6 KB, far past the 1232-byte single-UDP-packet budget that PQ-WireGuard designed for [S1][S2][S3][S28].
3. NIST IR 8547 final (Oct 27, 2026): all quantum-vulnerable signatures and key establishment (ECDSA, EdDSA, RSA, DH/ECDH/MQV) are "Deprecated after 2030 / Disallowed after 2035". This is stricter than the Nov 2024 draft, which did not deprecate ≥128-bit ECDSA and EdDSA before 2035 [S8][S12].
4. libp2p cannot meet a no-ECC rule: Noise is fixed to `Noise_XX_25519_ChaChaPoly_SHA256`, Ed25519 peer IDs are MUST, and the only PQ proposal (specs #723/#727, open) hybridizes X25519 + ML-KEM-768 for secrecy while keeping authentication classical [S39][S42][S43][S44].
5. KEM authentication (KEMTLS, PQNoise) cuts handshake bytes relative to signed-KEM, at the cost of implicit authentication until key confirmation, with weaker downgrade resilience and forward secrecy before it. pqXX costs an extra half round trip over XX. SRN must not send value-bearing payment messages before key confirmation [S24][S26].
6. Do not build on HQC or FN-DSA yet: neither FIPS 207 nor FIPS 206 has been published, even as a draft, per IR 8547 final and CSRC [S8][S9].

---

## 3. Payment channels and micropayments (item 3)

Research pass B. All sources accessed 2026-12-06. Source numbers [n] are global to this file (full list at the end of each item and repeated in "Top claims").

SRN design under comparison (spec/design-brief.md §7): payer P locks D on-chain; unidirectional hash chain w_0..w_n with domain-separated links `H("SRN-HC"|cid|i|w_i)`; optional P-signed checkpoints; exactly one claim per channel, by Q, valid only while height < T_expiry − Δ_safe; refund by P valid only at height ≥ T_expiry if no claim was included. The claim and refund windows do not overlap.

Text marked **Analysis** is my own reasoning from the cited mechanisms. It is not a claim made by any source.

---

#### 1. PayWord and MicroMint (Rivest & Shamir, 1996)

- **What it is:** PayWord is a credit-based micropayment scheme: the user signs a commitment to the root of a hash chain for each vendor, then pays one unit per revealed preimage. MicroMint is a broker-minted coin scheme with no public-key operations, in which a coin is a k-way hash collision.
- **Mechanism:**
  - The broker issues a signed certificate `C_U = {B, U, A_U, PK_U, E, I_U}_SK_B`. It is "a statement by B to any vendor that B will redeem authentic paywords produced by U turned in before the given expiration date (plus a day's grace)" [1, §3.1].
  - The user picks w_n at random and computes `w_i = h(w_{i+1})`. The user signs the commitment `M = {V, C_U, w_0, D, I_M}_SK_U`, which names the vendor V. Paywords "are vendor-specific and user-specific; they are of no value to another vendor" [1, §3.2].
  - A payment is `(w_i, i)` and is not signed. The rule: "for each commitment a vendor V is paid l cents, where (w_l, l) is the corresponding payment received with the largest index". Skipping preimages makes a larger payment. At the end of the day V sends B only the last payword and the commitment, and B verifies them with l hash applications [1, §3.2–3.3].
  - In MicroMint, coins are k-way collisions that are valid for one month. Double-spending is only detected after the fact: "the broker can detect a doubly-spent coin" and can "drop a large-scale cheater from the system". Small-scale cheaters may escape [1, §4.1].
- **Proves / assumes:**
  - There is no formal proof. The paper explicitly adopts "don't sweat the small stuff" [1, §1].
  - PayWord assumes a long-term trusted broker who extends credit. The vendor trusts B's certificate.
  - Double-spending against a single vendor is prevented by the per-vendor commitment plus the highest-index rule.
  - There is no mechanism to stop U from over-committing across many vendors, because the scheme is credit-based. The paper limits B's exposure only through certificate terms: per-vendor or per-day limits, hot lists, and refusing payment "if U's total expenditures over all vendors exceeds a specified limit per day". It concedes: "In these cases vendors share the risk with B" [1, §3.5].
  - The vendor must cache commitments until they expire. Otherwise U can replay old commitments and paywords [1, §3.2].
  - The authors tried and could not make probabilistic selection work in PayWord: "We couldn't make this idea work out, and leave this approach as an open problem" [1, end of §3.5].
- **Strongest known attack / failure:**
  - Across vendors, safety rests on the broker's credit. A user can sign commitments to arbitrarily many vendors and exceed what the user's account can pay. The defences are credit limits and expulsion, not cryptography [1, §3.5].
  - Payment is not tied to delivery. "The user bears the risk of losing the payment" unless the vendor is paid after delivery [1, §3.2].
  - Micali & Rivest later name PayWord's main problem: "A merchant cannot aggregate micropayments of different users" [16, §1.1].
  - None found in [1] beyond these admitted limits.
- **SRN should take / avoid:**
  - Take: the highest-index rule and per-payee binding. SRN's `cid` in every chain link has the same effect as PayWord's vendor-specific commitment, and it also blocks reuse of a chain across channels.
  - Take: SRN replaces broker credit with an on-chain escrow D, which removes PayWord's cross-vendor over-commitment risk. This matches the brief's §7 point "no deposit backs two channels".
  - Avoid: assuming B's "day's grace" semantics. SRN must define exactly which block heights count, and it does (see §2 analysis).
- **Sources:**
  1. [1] R. L. Rivest, A. Shamir, "PayWord and MicroMint: Two simple micropayment schemes", Security Protocols Workshop 1996 (LNCS 1189). Read from the PDF dated "April 27, 2001" on the title page, §§1–5, https://people.csail.mit.edu/rivest/pubs/RS96a.prepub.pdf, accessed 2026-12-06. Verified: read primary. The LNCS page range is not verified.

---

#### 2. Spilman-style unidirectional channels and the BIP-65 (CLTV) variant

- **What it is:** A Bitcoin channel in which the payer funds a 2-of-2 output and repeatedly signs ever-larger payouts to the payee, with a time-locked refund as the fallback.
- **Mechanism (Spilman's post [3]):**
  - TX1 funds a 2-of-2 multisig.
  - Before broadcasting TX1, the user creates TX2-Locked, a refund with nLockTime, and the payee (AP) countersigns it.
  - At each milestone the user signs TX2-Final with SIGHASH_SINGLE, returning the remaining balance to the user. The AP adds its own output, signs, and "can ... broadcast it at any point, closing the channel."
  - Spilman flags the expiry race himself: "AP must broadcast TX2-Final before nLockTime, but has no guarantee the user hasn't offered a bribe for miners by spending TX2-Locked with a large fee, e.g. a pissed off user spends TX2-Locked entirely to fees just to see if they can convince miners to wait for it." [3]
- **Refund-tx malleability (BIP-65 [2]):**
  - "The process by which the refund transaction is created is currently vulnerable to transaction malleability attacks, and additionally, requires the payor to store the refund" [2, Motivation › Payment Channels].
  - More generally, pre-signed nLockTime refunds "need to be created interactively, and additionally, are currently vulnerable to transaction malleability. CHECKLOCKTIMEVERIFY can be used ... replacing the interactive setup with a non-interactive setup, and additionally, making transaction malleability a non-issue" [2, Motivation › Non-interactive time-locked refunds].
  - The mechanism: the refund spends TX1 by txid, and a third party who malleates TX1's txid strands the refund. With CLTV the refund path lives in the output script, so no pre-signed transaction is needed.
- **Proves / assumes:**
  - There is no formal proof.
  - The payee must close before the locktime.
  - Miners are assumed to follow first-seen or fee rules. Spilman explicitly notes they may not [3].
  - After the locktime, both the payee's latest TX2-Final and the payer's refund are valid. The windows overlap, so the result is a fee/bribe race.
- **Strongest known attack / failure:**
  - At or after expiry, the payer can bribe miners with the refund [3].
  - Before SegWit and CLTV, malleability of the funding txid could strand the payer's refund [2].
- **SRN should take / avoid:**
  - SRN already avoids both failures. The refund is a native consensus rule (`ChannelRefund` valid iff height ≥ T_expiry and no claim), so no pre-signed transaction is needed and malleability is moot.
  - SRN also avoids the race. Claim and refund windows are disjoint, so the two transactions are never valid at the same height. Spilman's bribe-at-expiry race cannot happen at a single height.
  - **Analysis:** The cost of disjoint windows is that SRN turns a soft race into a hard deadline. A claim that is not included by height T_expiry − Δ_safe − 1 is lost even if P never acts. Q's safety therefore depends entirely on Q getting a claim included early. See the Δ_safe analysis in the "Strongest risk" section.
- **Sources:**
  2. [2] P. Todd, "BIP 65: OP_CHECKLOCKTIMEVERIFY", bitcoin/bips, sections "Motivation › Non-interactive time-locked refunds", "Payment Channels", "References". https://github.com/bitcoin/bips/blob/master/bip-0065.mediawiki (raw fetched), accessed 2026-12-06. Verified: read primary.
  3. [3] J. Spilman, "Re: [Bitcoin-development] Anti DoS for tx replacement", bitcoin-development mailing list, 2013-04-19 (Message-ID CA+CODZEQX_...), steps 0–6. https://lists.linuxfoundation.org/pipermail/bitcoin-dev/2013-April/002433.html (now served by a public-inbox mirror), accessed 2026-12-06. Verified: read primary. This is the post BIP-65 cites as "Jeremy Spilman Payment Channels".
  - Bitcoin wiki "Payment channels": not opened. BIP-65 and the original post were used instead.

---

#### 3. Lightning Network (Poon & Dryja 2016; BOLTs) and its attacks

- **What it is:** Bidirectional Bitcoin channels. Each new commitment revokes the old one by handing over a revocation secret. Multi-hop payments use HTLCs.
- **Mechanism:**
  - Old states are invalidated by penalty: "Invalidation is enforced by a bitcoin output script and dependent transactions which force the other party to give all their funds to the channel counterparty. By taking all funds as a penalty to give to the other, all old transactions are thereby invalidated" [4, §2.1].
  - `to_self_delay` "is the number of blocks that the other node's to-self outputs must be delayed, using OP_CHECKSEQUENCEVERIFY delays; this is how long it will have to wait in case of breakdown before redeeming its own funds" [5, open_channel]. It must be "sufficient to ensure the sender can irreversibly spend a commitment transaction output, in case of misbehavior by the receiver", and a receiver may reject it if it is "unreasonably large" [5].
  - Watchtowers have their origin in the paper's risks section. On data loss: "having a third party data storage service". On forgetting to broadcast: "having a designated third party ... An output fee can be added to create an incentive for this third party to watch the network" [4, §9.4–9.5].
- **Proves / assumes:**
  - Each party (or its delegate) must be online within the dispute window to punish a revoked state.
  - Transactions must confirm within the timelock: "If insufficient time is given, it is possible that timelocked transactions believed to be invalid will become valid, enabling coin theft by the counterparty" [4, §9.1].
  - Miners are assumed honest or uncoordinated. The paper treats paid miner censorship as "unlikely" [4, §9.7].
- **The deadline budget (most directly reusable for SRN):** BOLT 2 "cltv_expiry_delta Selection" [5] derives worst-case deadlines from:
  - reorg depth `R`;
  - grace period `G`;
  - inclusion delay `S`, of which it says "`S=12` should be considered a minimum", "`S` is also the parameter that may vary the most under attack".
  
  The terminal (payee) case must act `2R+G+S` blocks before expiry ("18 blocks is reasonable"). The forwarding delta is `3R+2G+2S` ("at least 34 is reasonable (R=2, G=2, S=12)") [5].
- **Known attacks (each verified):**
  - **Forced expiration spam (in the original paper).** "Forced expiration of many transactions may be the greatest systemic risk when using the Lightning Network. If a malicious participant creates many channels and forces them all to expire at once, these may overwhelm block data capacity ... The spam may delay transactions to the point where other locktimed transactions become valid" [4, §9.2]. The proposed mitigation is a "timestop": per Maxwell, "the clock can stop when blocks are full". Miners flag congested blocks, and those blocks do not count toward nSequence maturity [4, §3.3.1].
  - **Flood & Loot (Harris & Zohar 2020).** The attacker opens channels to victims and routes many HTLCs to them. It then makes all victims go to chain at once, so the victims' HTLC claims cannot all confirm before the timeout. "attacking only 85 channels simultaneously guarantees the attacker will be able to steal some funds, and that each additional attacked channel will have its funds stolen as well". The 85 holds "even if the maximal number of victims' transactions get into blocks (up to the block's limit)". Fewer channels are needed in practice because of low pre-set fees [6, Abstract, §1]. The attack exploits the fact that "The timeout for retrieving funds is known in advance and thus attacks can be timed so all victims attempt to send transactions to the blockchain at the same time" and that pre-set fees can be outbid [6, §1]. Mitigations discussed include reputation-based limits, fewer HTLCs per channel and anchor outputs [6, §6]. The 85 figure is the paper's model-based result.
  - **Time-dilation (Riard & Naumenko 2020).** The attacker eclipses the victim's Bitcoin node and delays block delivery, so the victim believes there is time left while the real chain passes the deadline. "it is currently possible to steal the total channel capacity by keeping a node eclipsed for as little as 2 hours". "running just 500 Sybil nodes allows an attacker to Eclipse 47% of newly deployed light clients". Once a victim is eclipsed the attack takes "hours to days" and "the attack success rate is approximately 93%". "simple detection techniques based on the slow block arrival alone are not effective" [7, Abstract, §1]. These are measurement- and model-based figures from the paper.
  - **Channel jamming / congestion (Mizrahi & Zohar).** The attacker locks HTLC slots or liquidity by sending payments it never settles. The abstract-level summary says the authors could disrupt LN by "locking most of its liquidity using less than half a bitcoin" [9]. Only the abstract was read, via a search summary.
  - **Replacement cycling (Riard, 2023).** The disclosure is CVE-2023-40231 (LDK), -40232 (Eclair), -40233 (LND) and -40234 (Core-Lightning), posted to bitcoin-dev and lightning-dev on 2023-10-16 [8].
    - Mechanism: the attacker broadcasts an HTLC-preimage spend that replaces the victim's HTLC-timeout in mempools, then replaces the attacker's own transaction. This evicts both, and the attacker repeats until the upstream timelock expires.
    - Deployed mitigations: aggressive rebroadcasting, mempool preimage scanning, and larger CLTV deltas, with defaults "Eclair 144, LND 80, LDK 72, Core-Lightning 34" as quoted in [8].
    - Riard argues the mitigations are partial [8].
- **Strongest known attack / failure:** Every attack above has the same root: a time-critical on-chain action whose deadline is public and whose inclusion an adversary can delay. The tools are congestion (forced expiration, Flood & Loot), view delay (time-dilation) and mempool manipulation (replacement cycling).
- **SRN should take / avoid:**
  - SRN avoids revocation entirely. With a unidirectional hash chain, any older preimage pays Q less, so Q gains nothing by publishing stale state, and P cannot publish state at all (claims are Q-only). This removes LN's penalty/watchtower need for "stale state". It matches Raiden's monotone transferred_amount argument [10]. **Analysis.**
  - SRN keeps the same root vulnerability. Q's claim must be included before a public deadline, T_expiry − Δ_safe, which is in the ChannelOpen record. So SRN inherits forced-expiration spam and Flood-&-Loot-style congestion. If many channels' windows end at the same height, a payer-attacker (or one entity paying many relays) can congest blocks near the deadline and recover all deposits by refund after receiving service.
    - Time-dilation applies directly: an eclipsed Q underestimates the height.
    - Replacement cycling largely does **not** apply, provided only Q can spend the channel before T_expiry and P has no conflicting spend of the same input. **Analysis.** Re-check this if claim fees are paid from a shared or conflicting input.
  - Adopt BOLT 2's `R/G/S` budget explicitly for Q's local claim deadline. Consider (a) a timestop-style rule [4, §3.3.1] that extends claim windows during full blocks, (b) jittered or randomized T_expiry so windows do not cluster, and (c) a fee-bump path for claims, since Flood & Loot exploits pre-set fees [6].
- **Sources:**
  4. [4] J. Poon, T. Dryja, "The Bitcoin Lightning Network: Scalable Off-Chain Instant Payments", DRAFT Version 0.5.9.2, 2016-01-14, §2.1, §3.3.1 (Timestop), §9.1–9.7 (Risks). https://lightning.network/lightning-network-paper.pdf, accessed 2026-12-06. Verified: read primary.
  5. [5] Lightning BOLT #2, "Peer Protocol for Channel Management", sections "The open_channel Message" and "cltv_expiry_delta Selection". https://github.com/lightning/bolts/blob/master/02-peer-protocol.md (raw master), accessed 2026-12-06. Verified: read primary.
  6. [6] J. Harris, A. Zohar, "Flood & Loot: A Systemic Attack On The Lightning Network", arXiv:2006.08513v4 (2020-08-27), Abstract, §1, §6. https://arxiv.org/abs/2006.08513, accessed 2026-12-06. Verified: read primary. The venue (ACM AFT 2020) is UNVERIFIED because the arXiv metadata has no journal-ref.
  7. [7] A. Riard, G. Naumenko, "Time-Dilation Attacks on the Lightning Network", arXiv:2006.01418v1 (2020-06-02), Abstract, §1. https://arxiv.org/abs/2006.01418, accessed 2026-12-06. Verified: read primary (abstract and introduction). The venue is UNVERIFIED.
  8. [8] A. Riard, "Full Disclosure: CVE-2023-40231 / CVE-2023-40232 / CVE-2023-40233 / CVE-2023-40234 'All your mempool are belong to us'", bitcoin-dev, 2023-10-16. Read as quoted in full in the reply by ziggie1984 (2023-10-17) at https://go.mail-archive.com/redacted/msg13008.html, accessed 2026-12-06. Verified: secondary (archive copy quoting the primary).
  9. [9] A. Mizrahi, A. Zohar, "Congestion Attacks in Payment Channel Networks", arXiv:2002.06564; FC 2021, LNCS 12675. https://arxiv.org/abs/2002.06564, accessed 2026-12-06. Verified: secondary (search-engine summary of the abstract; paper not opened).

---

#### 4. Raiden Network (Ethereum state channels)

- **What it is:** Bidirectional ERC-20 payment channels on Ethereum. Each side signs balance proofs, and the channel settles after a challenge period.
- **Mechanism:**
  - `balance_hash = keccak256(transferred_amount || locked_amount || locksroot)`.
  - `transferred_amount` is a "Monotonically increasing amount of tokens transferred by a channel participant". The nonce is "Strictly monotonic ... starts at 1".
  - `closeChannel` "initiates an uncooperative settlement and marks the start of the challenge period". The non-closer submits the closer's latest proof via `updateNonClosingBalanceProof`, which anyone can call because it carries both signatures, so Monitoring Services can do it.
  - `settle_timeout` is the "Number of blocks that need to be mined between a call to closeChannel and settleChannel", bounded by registry `settlement_timeout_min` and `settlement_timeout_max` [10].
- **Proves / assumes:**
  - The non-closing party, or a Monitoring Service, is online within `settle_timeout`.
  - Ethereum must include the update before settlement.
- **Strongest known attack / failure:** none found in the spec page [10]. The structural risk is the same online-within-window requirement as LN.
- **SRN should take / avoid:**
  - Take: the monotone-amount argument. SRN's hash chain is monotone by construction, so SRN needs no challenge period.
  - Take: a third party can submit on Q's behalf only if the claim payout destination is fixed to Q. This is Raiden's pattern of a "double-signed update anyone can submit". SRN could let a watch service submit Q's claim while still binding payout to Q, which reduces the A3 liveness assumption. **Analysis.**
- **Sources:**
  10. [10] Raiden Network, "Raiden Network Specification › Smart Contracts", sections Balance Proof, closeChannel, updateNonClosingBalanceProof, settleChannel, settle_timeout. https://raiden-network-specification.readthedocs.io/en/latest/smart_contracts.html, accessed 2026-12-06. Verified: read primary (via fetch summary with quotes). Numeric timeout bounds were not given on that page.

---

#### 5. Orchid probabilistic nanopayments (Orchid Labs whitepaper v2.0, 2019)

- **What it is:** Ethereum-based lottery-ticket payments for VPN and relay bandwidth. One payer account (escrow) pays many receivers, and a separate penalty deposit deters front-running.
- **Mechanism:**
  - The receiver sends a hash commitment to its random number. The sender returns a signed Ticket that includes its own random number.
  - A ticket wins with probability r_win and pays face value V_Ticket. Winners are redeemed on-chain at "about 100K gas" [11, §5.3, §5.5].
  - Orchid changes MICROPAY1's assumption "Each Payment escrow can only be used by one Receiver to avoid double spends" to "Each Payment escrow can be used by multiple Receivers", and adds the requirement that "There must be a way to mitigate depletion of funds by two distinct Receivers" [11, §5.3.1].
  - A separate **Membership** (penalty) balance is slashed on front-running [11, §5.10].
- **Proves / assumes:**
  - Receivers are protected only in expectation, under rational-actor assumptions: "rational actors will not choose attacks where the cost of an attack is greater than the expected net benefit" [11, §5.10].
  - Single-payee front-running is deterred if `V_Ticket − V_txn < B_Membership − V_txn` [11, §5.10.1].
  - For n near-simultaneous winners the bound becomes `n·(V_Ticket − V_txn) < B_Membership − V_txn`. The paper admits that if n is unbounded the penalty "begins to scale linearly with the number of Receivers ... making the Orchid nanopayments scheme no more fund-distribution efficient than other payment methods" [11, §5.10.2].
  - Orchid then assumes a bound on the expected number of collisions within a propagation window Δ, using low r_win and high V_Ticket. Its tables give collision rates from "~52.41%" (bad parameters, n=100) down to "~0.00742%" (good parameters, n=100) [11, §5.10.2].
  - The paper concedes the model does not cover a payer who monitors all receivers [11, §5.10.2].
  - It also assumes receivers reject further payments once they learn of another receiver's win. "It is up to the Receiver to only accept payments that conform to safe parameters" [11, §5.10, §5.10.2].
  - Variance is real: with 10 expected winners, "a ~1.8% chance that the account will deplete in only 2 months or less". With 1 expected winner, "~30%" [11, §5.9].
- **Strongest known attack / failure:**
  - The paper itself names payer multi-entity front-running and benign payment races (collisions) as the residual risk. Mitigation is only probabilistic and economic [11, §5.10.2–5.10.3].
  - It also notes that eclipse attacks are "potentially harmful" [11, §5.6].
  - I found no independent attack paper on deployed Orchid. Searched: one web search.
- **SRN should take / avoid:**
  - Avoid, for now, the shared-escrow lottery model. It buys capital efficiency (one deposit backs all payees; Orchid's "Fund Distribution Factor" of 1 versus 1/C for channels [11, §5.3]) at the cost of a penalty deposit, rational-actor assumptions and parameter tuning. SRN's per-channel escrow ("no deposit backs two channels") is strictly simpler and deterministic.
  - Note the trade-off honestly in the spec. SRN's capital lock-up scales with the number of payees: a client paying C relays locks C deposits.
  - If SRN ever adds probabilistic tickets, it inherits the full front-running analysis below and needs a penalty deposit sized for the worst-case number of concurrent winners, not the expected number.
- **Sources:**
  11. [11] J. S. Cannell, J. Sheek, J. Freeman, G. Hazel, J. Rodriguez-Mueller, E. Hou, B. J. Fox, S. Waterhouse, "Orchid: A Decentralized Network Routing Market", Version 2.0, 2019-11-18, §5.3, §5.3.1, §5.5, §5.6, §5.9, §5.10–5.10.3. Third-party-hosted copy at https://academy.bit2me.com/wp-content/uploads/2021/11/orchid-oxt-whitepaper-english.pdf (orchid.com's whitepaper URL redirects to a 404), accessed 2026-12-06. Verified: read primary, but the host is not Orchid.

---

#### 6. Interledger (ILPv4, RFC 0027) and STREAM (RFC 0029)

- **What it is:** A packet-switched value transfer protocol. Connectors forward small ILP Prepare/Fulfill/Reject packets, and settlement happens outside ILP.
- **Mechanism:**
  - Peers keep bilateral accounts. "Accounts may be pre-funded (in which case the customer or peer trusts the connector for the value of the account balance) or post-funded (in which case the connector trusts the customer or peer for the amount the account is allowed to go negative)" [12, Terminology].
  - Payment channels are used only for rebalancing. Peers "may exchange a signed claim after every ILP packet is fulfilled to keep the trust limit as low as a single packet's value" [12, Relation to ledgers].
  - ILPv4 "will most likely NOT use conditional channels ... that enforce Hashed Timelock Contracts", to keep packet timeouts short and avoid the "free option problem" [12].
  - STREAM splits money and data into many packets. Fulfillments are HMACs derived from a shared secret, and the condition is SHA-256 of the fulfillment [13, §6.2].
- **Proves / assumes:** Explicit bilateral trust up to a configured limit. Connectors "may refuse to process further ILP packets if an account balance goes too low" [12]. There is no trustless guarantee across hops. Atomicity is per packet, and the per-packet amount is the exposure.
- **Strongest known attack / failure:** By design, a counterparty can default on an unsettled balance up to the trust limit. STREAM notes that "destination units can be manipulated by the receiver (by using a connector with an exchange rate they control)" [13]. No incident sources were looked up.
- **SRN should take / avoid:**
  - Take: ILP's framing of the residual exposure as an explicit, per-peer trust limit equal to the settlement granularity. SRN's relay credit window Wc (§8 of the brief) is exactly this. The spec should name it a bilateral credit limit and size it in value, not bytes.
  - Take: ILP's reasoning for unconditional channels plus short off-chain timeouts over HTLCs. It supports SRN's choice of HTLC-free unidirectional channels per hop.
- **Sources:**
  12. [12] Interledger, "Interledger Protocol V4 (ILPv4)", RFC 0027, sections Terminology (Account, Balance, Funding and Rebalancing, Bandwidth), "Relation to ledgers / payment channels", Flow steps 4–10. https://github.com/interledger/rfcs/blob/master/0027-interledger-protocol-4/0027-interledger-protocol-4.md, accessed 2026-12-06. Verified: read primary.
  13. [13] Interledger, "STREAM: A Multiplexed Money and Data Transport for ILP", RFC 0029 (file 0029-stream/0029-stream.md exists in interledger/rfcs), §6.1–6.2. https://interledger.org/developers/rfcs/stream-protocol/, accessed 2026-12-06. Verified: read primary (via fetch summary).

---

#### 7. Probabilistic micropayments: Wheeler (1996), Rivest (FC'97), Micali & Rivest (CT-RSA 2002)

- **What it is:** Paying an expected value: each micropayment is a lottery ticket that pays 1/s times its value with probability s.
- **Mechanism:**
  - **Rivest 1997.** In the "standard" version the issuer is also the buyer, holding a bank credential. The recipient supplies h(w), so the indicator is internal [14, §3]. In the PayWord-based variant, ticket i wins iff `x_i mod 1000 == w_i mod 1000`, where w is the root of a vendor hash chain, so the vendor can prove a win by revealing w_i [14, §3].
  - **Micali–Rivest MR1.** The check is `C = SIG_U(T)`. It is payable iff `F(SIG_M(C)) < s`, using a *deterministic* merchant signature, so payability is fixed but unpredictable to U and the scheme is non-interactive [16, §2.1].
  - **MR2** "solves the problem that probabilistic schemes such as Rivest's lottery scheme and MR1 may — by bad luck — charge the user more than the total value of the checks he has written", by tying charging to check serial numbers [16, §1.2].
  - MR1 is explicitly motivated by "a packet to pay for its bandwidth as it travels along a precomputed route, where the intermediate routers have known public keys" [16, §2]. This is a direct prior-art match for SRN relay payment.
- **Proves / assumes:**
  - The scheme relies on a bank. Over-issuance is not prevented: "The issuer may issue as many electronic lottery tickets as he likes, to whomever he likes", "There is a risk that the user may issue too many winning tickets, and be unable to pay". "In the simplest model, the recipient (vendor) absorbs this risk" and bad issuers are not re-certified [14, §3].
  - In the bank-as-issuer variant, "There is a risk that the buyer will give the same ticket to more than one vendor, and so 'double spend'" [14, §4].
  - With external indicators, bank–issuer collusion can bias outcomes [14, §5].
- **Strongest known attack / failure:**
  - Over-issuance and double-spending across payees, where the payer writes more winning tickets than its funds. This is the problem every decentralized successor (§8–§10) has to solve.
  - Separately, user variance risk (MR2's motivation) [16, §1.1–1.2].
- **SRN should take / avoid:**
  - Avoid for v1. Without a bank, over-issuance must be backed by a penalty deposit (§8–§10).
  - Keep MR1 as the citation for "router per-packet probabilistic payment" if SRN later wants per-packet payments to relays without opening one channel per relay.
- **Sources:**
  14. [14] R. L. Rivest, "Electronic Lottery Tickets as Micropayments", Financial Cryptography 1997. The PDF is page-numbered 310–314; the FC'97 venue comes from the task brief and is not printed in the extracted text. §§2–5 and Postscript. https://people.csail.mit.edu/rivest/pubs/Riv97b.pdf, accessed 2026-12-06. Verified: read primary.
  15. [15] D. Wheeler, "Transactions Using Bets", Security Protocols (ed. M. Lomas), LNCS 1189, Springer 1996, pp. 89–92. Verified: secondary only (citation as given in [14], reference 11). Paper not opened.
  16. [16] S. Micali, R. L. Rivest, "Micropayments Revisited", CT-RSA 2002. Venue per the task brief; the prepub PDF does not print it. Abstract, §1.1, §1.2, §2, §2.1. https://people.csail.mit.edu/rivest/pubs/MR02a.prepub.pdf, accessed 2026-12-06. Verified: read primary (pp. 1–6).

---

#### 8. Pass & shelat, "Micropayments for Decentralized Currencies" (ACM CCS 2015): MICROPAY1/2/3

- **What it is:** The first lottery micropayments on a cryptocurrency, with the ticket backed by an on-chain escrow instead of a bank.
- **Mechanism:**
  - **MICROPAY1.** U moves 100X into an escrow address whose release condition Π_esc checks a commitment-based coin toss. M sends `(c = Com(r1; s), a2)`. U returns `σ = Sig_esc(c, r2, a2)`. M can spend the escrow iff the toss wins (for example, "ends with 00"). This "cannot be directly implemented today because of limitations in crypto-currency scripting languages" but can be on Ethereum-like chains [17, §1, §2.1].
  - **MICROPAY2.** A Verifiable Transaction Service (VTS) T co-signs releases only for winning tickets and publishes the witness, so misbehaviour is publicly detectable. "If the VTS only agrees to sign the escrow release once, MICROPAY2 implements fast transaction validation times" [17, §1, §2.2].
  - **MICROPAY3.** T is invoked only on disputes. It explicitly addresses payer front-running: "whenever U learns that M received a winning ticket, it may try to spend the escrow back to itself before M can claim the escrow". The fix uses two escrows. M moves escrow 1 to escrow 2, and escrow 2 can only go to M (with U or T) or back to U (with T, after "an appropriate amount of time (say 10 minutes), to ensure that any merchant that has a prize to claim has time to do it") [17, §2.3].
  - The VTS must process winners "in near real-time to mitigate double-spending attacks" [17, §5 VTS performance].
- **Proves / assumes:**
  - MICROPAY1 needs no trusted party but needs expressive scripts and on-chain confirmation latency.
  - MICROPAY2/3 rely on a publicly verifiable (not blindly trusted) third party that is online.
  - Honest-majority ledger: "we here ignore how miners are incentivized to ensure that the ledger is available and not manipulated" [17, §2].
  - The escrow funds exactly one winning payment. **Analysis from §2.1:** if U hands tickets against the same escrow to many merchants and two of them win, only the first redemption is paid. The CCS text I read does not give a penalty deposit for this. The penalty-deposit construction comes from DAM and MicroCash (§9–§10). Later work (MicroCash [19, §2]) describes MICROPAY as supporting "only ... sequential micropayments".
- **Strongest known attack / failure:** In MICROPAY1, the payer's escrow withdrawal races the merchant's winning redemption (front-running), and multiple winners race for one escrow (cross-payee double-spend). MICROPAY3 fixes front-running only with T's help and a wait period.
- **SRN should take / avoid:**
  - Take the MICROPAY3 lesson: never give the payer a unilateral spend path that competes with the payee's claim inside the claim window. SRN satisfies this. Refund is only valid at ≥ T_expiry, and the claim is only valid before T_expiry − Δ_safe.
  - Avoid probabilistic tickets in v1 (see the explainer below).
- **Sources:**
  17. [17] R. Pass, a. shelat, "Micropayments for Decentralized Currencies", ACM CCS 2015, DOI 10.1145/2810103.2813713, §1, §2, §2.1–2.4, §5 (VTS performance). https://shelat.khoury.northeastern.edu/dl/micropay2.pdf, accessed 2026-12-06. Verified: read primary. ePrint 2016/332 was blocked (HTTP 403).

---

#### 9. Chiesa, Green, Liu, Miao, Miers, Mishra, "Decentralized Anonymous Micropayments" (EUROCRYPT 2017)

- **What it is:** Zerocash-based private, offline probabilistic payments ("DAM schemes"), using a new "fractional message transfer" primitive.
- **Mechanism / assumptions (abstract-level only):**
  - The paper gives an economic analysis that bounds a cheater's extra utility for "virtually any probabilistic payment scheme with offline validation".
  - It deters double-spending "by way of advance deposits that are revoked when cheating is detected".
  - It states that double-spending "in our setting cannot be prevented" [18].
- **Strongest known attack / failure:** By the paper's own framing, an offline payer can always issue the same lottery funds to more payees than the escrow covers. Only deterrence after detection is possible [18].
- **SRN should take / avoid:** Use this as the authoritative citation that offline probabilistic payments cannot prevent double-spending and can only deter it with deposits. That is the strongest argument for SRN's deterministic per-channel escrow.
- **Sources:**
  18. [18] A. Chiesa, M. Green, J. Liu, P. Miao, I. Miers, P. Mishra, "Decentralized Anonymous Micropayments", EUROCRYPT 2017, LNCS 10211, pp. 609–642 (venue and pages from search-result metadata); IACR ePrint 2016/1033. Abstract read via https://cdecker.github.io/btcresearch/2016/chiesa2016anonymous.html and search snippet, accessed 2026-12-06. Verified: read abstract only. The full text was blocked (eprint.iacr.org and iacr.org archive returned 403 / Cloudflare challenge). The term "double-spend tolerance" and the exact deposit formula are UNVERIFIED.

#### 10. (Added) Almashaqbeh, Bishop, Cappos, "MicroCash" (FC 2020): the concrete penalty-escrow construction

- **What it is:** Decentralized probabilistic micropayments with concurrent payees, using a payment escrow plus a penalty escrow enforced by miners.
- **Mechanism:**
  - The customer creates a payment escrow and a penalty escrow. Miners check at creation that the payment escrow covers all winning tickets and that `B_penalty` meets a game-theoretic lower bound. The paper reports `B_penalty > 477.6 coins` for its example parameters [19, §4–§5].
  - Ticket sequence numbers per issue round stop over-issuance beyond `tkt_rate`.
  - Duplicate issuance is "detect-and-punish": a proof of cheating burns the penalty escrow.
  - Front-running ("withdraws the payment escrow before paying merchants") is prevented structurally: "A customer does not control any of the escrows it owns. Instead, fund release is triggered only by the receipt of a valid winning lottery ticket ... or a valid proof-of-cheating" [19, §3, §6].
- **Proves / assumes:**
  - Rational participants and an honest-majority chain. "Hash functions are modeled as random oracles".
  - It also assumes TLS-like secure channels [19, §3].
- **SRN should take / avoid:** If SRN ever goes probabilistic, take MicroCash's rule that the payer has no unilateral withdrawal path during the ticket's validity, plus its miner-checked penalty sizing. Burning the penalty (rather than paying it to the victim) also fits SRN's burn design.
- **Sources:**
  19. [19] G. Almashaqbeh, A. Bishop, J. Cappos, "MicroCash: Practical Concurrent Processing of Micropayments", arXiv:1911.08520; FC 2020 (Springer DOI 10.1007/978-3-030-51280-4_13 per search listing). §2 Related work, §3 Threat model, §5 Lower bound for B_penalty, §6 Security analysis. https://arxiv.org/abs/1911.08520, accessed 2026-12-06. Verified: read primary.

---

#### 11. Hash-chain channels in practice: EthWord ("Deploying PayWord on Ethereum") and Filecoin payment channels

- **EthWord**
  - **What it is:** PayWord ported to an Ethereum contract. This is the closest deployed analogue of SRN §7.
  - **Mechanism:** The constructor stores `channelRecipient`, `channelSender`, `startDate = now`, `channelTimeout`, `channelMargin` (unit value) and `channelTip` (chain anchor).
    - `CloseChannel(_word, _wordCount)` requires `msg.sender == channelRecipient`, hashes `_word` `_wordCount` times with keccak256 to match the tip, pays `_wordCount * channelMargin`, and selfdestructs the remainder to the sender.
    - `ChannelTimeout()` requires `now >= startDate + channelTimeout` and selfdestructs to the sender [21].
  - **Weaknesses visible in the code (Analysis of [21]):**
    - (a) There is no claim deadline: CloseChannel stays valid after timeout, so claim and refund overlap. This recreates Spilman's race at expiry.
    - (b) Time is measured by `now` (block timestamp), not height.
    - (c) The hash chain has no domain separation (plain `keccak256(word)`), so the same chain could be reused across contracts.
    - (d) On-chain verification gas is linear in `_wordCount` with no checkpoint.
    - (e) There is no explicit `amount ≤ balance` check; `send` simply fails.
  - SRN's design fixes (a)–(d): disjoint windows, height-based expiry, `cid|i` domain separation, and P-signed checkpoints.
  - The paper reports EthWord is cheaper than standard transfers beyond about 16 payments (secondary; see below).
- **Filecoin payment channels**
  - **Mechanism:** Signed vouchers on per-channel *lanes*, each with a strictly increasing nonce ("Nonce is set by From to prevent redemption of stale vouchers on a lane"); amounts are not necessarily increasing.
    - Optional `TimeLockMin/Max` and `SecretPreimage`.
    - `Settle` (by either party) starts a 12-hour window in which "either party" may submit outstanding vouchers. `Collect` then pays `ToSend` and refunds the rest.
    - "Vouchers can be redeemed at any time up to Collect" [22].
  - **SRN should take / avoid:** Lanes are a way to run many logical streams (for example, one per circuit) under one on-chain deposit. SRN's one-claim-per-channel rule forgoes this, so consider lanes only if channel-open cost dominates. Filecoin's post-Settle window is a grace period after closing is initiated. SRN instead fixes everything at open via T_expiry. **Analysis.**
- **Sources:**
  20. [20] M. Elsheikh, J. Clark, A. M. Youssef, "Short Paper: Deploying PayWord on Ethereum", FC 2019 (LNCS, published 2020), pp. 82–90, DOI 10.1007/978-3-030-43725-1_7 (metadata via https://api.crossref.org/works/10.1007/978-3-030-43725-1_7), accessed 2026-12-06. Verified: metadata only. The ">16 payments" cost crossover is secondary (search summary), paper not opened.
  21. [21] HSG88/Payment-Channel, `contracts/EthWord.sol` (README: accompanying code for "An Efficient Unidirectional Micropayment Channel on Ethereum"). https://github.com/HSG88/Payment-Channel/blob/master/contracts/EthWord.sol, accessed 2026-12-06. Verified: read primary code. That this repository is the code of [20] is UNVERIFIED.
  22. [22] Filecoin Spec, "Payment Channels" (Vouchers and Lanes, Settle, Collect). https://spec.filecoin.io/systems/filecoin_token/payment_channels/, accessed 2026-12-06. Verified: read primary (via fetch summary). The SettleDelay epoch constant is not confirmed.

---

### Explainer: double-spending and front-running with probabilistic payments

The setup: a probabilistic payment sends a lottery ticket worth V/p that wins with probability p. One deposit B backs many tickets, because the payer expects only a fraction to win. Two failures follow, and both come from the payer controlling a deposit that is not pre-assigned to a payee.

1. **Cross-payee double-spend (over-issuance).** The payer issues tickets against the same B to many payees, or the same ticket to several payees. If more than B/(V/p) of them win, later winners are unpaid.
   - Rivest already flagged this, for the bank-issued case [14, §4], and let vendors absorb it in the credit model [14, §3].
   - With validation offline (the payee cannot see other payees' tickets), it cannot be prevented, only deterred [18].
   - Even honest payers cause benign collisions when two winners land within one propagation delay Δ [11, §5.10.3].
2. **Front-running.** When a payee announces or broadcasts a winning ticket, the payer races it with a withdrawal of the escrow, or (in Orchid) a competing redemption, and the payer's transaction is mined first [17, §2.3; 11, §5.10.1; 19, §3].

**Known mitigations:**
- (a) Take the payer's unilateral withdrawal path away while tickets are live. Examples: MICROPAY3's two-escrow construction with a TTP and a wait period [17, §2.3]; MicroCash, where release happens only on a winning ticket or a proof of cheating [19, §6]; time-locked withdrawals in deployed systems (UNVERIFIED for Orchid's contract).
- (b) Use a **penalty deposit** that is slashed or burned on detected double-spend. It must exceed the cheater's maximum extra utility.
  - Orchid: `n·(V_Ticket − V_txn) < B_Membership − V_txn` for n colliding winners, relaxed to an expected-collision bound [11, §5.10.2].
  - MicroCash: a game-theoretic lower bound that miners check [19, §5].
  - DAM: deposits revoked on detection [18].
- (c) Tune parameters: low p and high V reduce the collision rate within Δ [11, §5.10.2].
- (d) Use a verifiable third party that signs each release once [17, §2.2].

All of these rest on rational-actor or TTP assumptions and on the payee seeing other payees' redemptions in time. **SRN avoids the whole class** by giving each channel its own escrow bound to one payee and to a deterministic preimage count. The price is capital fragmentation: deposits scale with the number of payees [11, §5.3 table].

---

### Strongest risk SRN inherits, with prior art

**1. Claim-vs-expiry deadline under congestion, censorship, eclipse or reorg. This is the main risk.** Every prior system with a payee-side deadline has been attacked by delaying the payee's on-chain action until the deadline passes:
- forced-expiration spam [4, §9.2];
- Flood & Loot, 85 channels in the model [6];
- time-dilation, about 2 hours of eclipse [7];
- replacement cycling [8];
- miner bribery at expiry in Spilman channels [3].

SRN's disjoint windows remove the same-height race and the bribery-at-expiry race, but not the deadline. T_expiry is public on-chain, so an attacker can cluster many channels' deadlines and congest the chain, or eclipse a relay's chain view. A dishonest payer then gets the full refund after receiving service.

**Analysis: Δ_safe does not do what the brief's edge case says.** The brief (§7) says a reorg that removes a claim "leaves Q time to re-submit iff Δ_safe ≥ reorg depth bound".
- Under the stated validity rule (claim valid iff *inclusion* height < T_expiry − Δ_safe), Δ_safe buys a different guarantee. It is the minimum reorg depth that can turn a confirmed claim into a valid refund. A competing branch must exclude the claim and reach height T_expiry, so it must replace at least T_expiry − h_claim > Δ_safe blocks.
- Δ_safe gives Q **no** extra time to re-submit. Once the honest tip is past T_expiry − Δ_safe, a claim knocked out by a reorg can never be re-included.
- So Q's real safety requires a separate local deadline, analogous to BOLT 2's terminal `2R+G+S` [5]: Q submits by `T_expiry − Δ_safe − (2R + G + S)`, with S sized for attack conditions ("S=12 should be considered a minimum" [5]).
- Recommendation: specify both parameters, and make the A3 window W_claim refer to this local deadline.

**2. Payee liveness (A3).** As with LN [4, §9.5] and Raiden [10], an offline payee loses. Mitigations:
- Raiden-style delegated submission, where a third party may submit Q's signed claim but payout is fixed to Q [10]. **Analysis.**
- Long T_expiry relative to W_claim.

**3. Front-running by P (must-check).** P knows every preimage of its own chain. If anyone other than Q could submit a `ChannelClaim`, P could close the channel first with a low-depth (or 0-unit) claim, since "first included wins" and "claim of 0 units allowed". This is exactly the front-running in [17, §2.3] and [11, §5.10.1].
- The brief says "Claim (by Q)". The spec must make Q's signature, or payout-to-Q with only Q able to authorize, a consensus rule.
- EthWord enforces `msg.sender == channelRecipient` [21]. **Analysis.**

**4. Griefing and capital lock.** In SRN only P locks capital, so LN-style jamming of the payee's liquidity [9] has no direct analogue.
- The payee's exposure is the unpaid credit window Wc, which is ILP's bilateral trust limit [12].
- A residual risk is dust channels: if Q's on-chain claim fee exceeds the channel's value, Q rationally never claims, and P gets service up to Wc for free. Mitigation: a minimum D, or a fee-aware acceptance rule at Q. **Analysis.**

---

### Not found / unverified

- PayWord's LNCS 1189 page range: not verified. The read PDF is the 2001-dated revision.
- Rivest FC'97 venue and pages: not printed in the extracted PDF text (pages numbered 310–314). The venue is taken from the brief.
- Micali & Rivest CT-RSA 2002 venue: not printed on the prepub PDF. The venue is taken from the brief.
- Wheeler, "Transactions Using Bets" (LNCS 1189, pp. 89–92): citation verified only via Rivest's reference list [14]. Content not read.
- DAM (Chiesa et al.): full text blocked (eprint.iacr.org and iacr.org returned 403 / Cloudflare). Only the abstract and the search snippet were read. The "double-spend tolerance" term and the exact deposit formula are UNVERIFIED.
- Pass & shelat: the CCS text I read has no explicit penalty-escrow for multiple merchants winning on one escrow. Slides found by search say "the amount of this penalty is not specified" (secondary; not opened). The "penalty" construction is attributed here to DAM and MicroCash instead.
- Flood & Loot and Time-dilation venues (AFT 2020 / other): UNVERIFIED (no journal-ref in arXiv metadata).
- Channel jamming: only the Mizrahi–Zohar abstract summary was seen. "Unjamming Lightning" (Shikhelman & Tikhomirov) was not found by one search: UNVERIFIED.
- Replacement cycling: the primary bitcoin-dev post was read via an archive mirror quoting it in full, not from the original list archive.
- Orchid: the deployed contract's unlock/warn delay for escrow withdrawal was not checked. The whitepaper copy is third-party-hosted (orchid.com's URL 404s).
- "Deploying PayWord on Ethereum" (FC 2019): paper not opened. The >16-payment crossover is secondary. The link between the HSG88 repo and that paper is unverified.
- Filecoin SettleDelay epoch constant: not confirmed (spec text says 12 hours).
- Bitcoin wiki "Payment channels" page: not opened (BIP-65 and the original Spilman post used instead).
- Watchtower-specific BOLT: none exists in the BOLTs I checked. The watchtower origin cited is LN paper §9.4–9.5. Outsourcing papers (for example, PISA) were not read.

### Top claims for SRN

1. Claim-before-deadline is the attack surface that LN-family systems have repeatedly been exploited through: forced-expiration spam was called "the greatest systemic risk" [4, §9.2]; Flood & Loot needs only 85 simultaneous channels in its model [6]; time-dilation steals with about 2 h of eclipse [7]; replacement cycling led to four CVEs [8]. SRN's public T_expiry inherits this class. [4][6][7][8]
2. Δ_safe as specified (inclusion height < T_expiry − Δ_safe) bounds the reorg depth needed to flip a claim into a refund. It does not give Q time to re-submit. SRN needs a separate payee deadline such as BOLT 2's `2R+G+S` (S ≥ 12 "minimum", larger under attack). (Analysis based on [5].)
3. A unidirectional monotone chain removes stale-state publication and revocation. Disjoint windows also remove Spilman's bribe-at-expiry race ("no guarantee the user hasn't offered a bribe for miners") and EthWord's overlapping close/timeout paths. [3][21][10]
4. Offline probabilistic payments cannot prevent cross-payee double-spending, only deter it with penalty deposits that scale with concurrent winners (Orchid: `n·(V_Ticket − V_txn) < B_Membership − V_txn`). SRN's per-channel escrow avoids this at the cost of capital that grows with the number of payees. [18][11][19]
5. Claims must be payee-authorized by consensus. P knows all preimages, so an open "first claim wins" rule lets P front-run with a 0-unit claim. This is the known front-running pattern. [17, §2.3][11, §5.10.1][21]
6. The relay credit window Wc is ILP's bilateral trust limit. ILP keeps it "as low as a single packet's value" by signing a claim per fulfilled packet, and SRN should state Wc in value terms. [12]

---

## 4. Relay and bandwidth incentives: who stops self-dealing, and how (item 4)

Two independent passes. §4A covers relay and anonymity networks and the academic Sybil-proofness results. §4B covers DePIN and usage-reward systems. Pocket Network and Helium HIP-10 appear in both, read separately, and the figures agree.

### 4A. Relay, anonymity and bandwidth networks; Sybil-proof reward theory

Research pass C1. All sources accessed 2026-12-06. The question for every system: **(a) does reward depend on measured traffic volume? (b) if yes, what stops an operator sending traffic to itself? (c) if no, what is rewarded instead and what does it cost?**

Quick answer table (details and sources below):

| System | Reward depends on volume? | What stops self-dealing / what is rewarded instead |
|---|---|---|
| Nym (mixnet) | No for mix nodes today (equal work share per active node) | Stake saturation + performance from monitor test packets; reward from a mixmining pool. Gateways are paid from user fees, so self-use is only a refund |
| Orchid | Yes, but only client-to-provider payments | No issuance at all ("There is no inflation"); self-payment is a transfer to yourself minus gas. Traffic share comes from stake, not from volume |
| Tor (deployed) | No payments | Volunteers. Bandwidth weights are measured, and they have been inflated 89x to 177x by lying relays |
| Tor research (Gold Star, PAR, BRAIDS, LIRA, TEARS) | Mostly measured bandwidth, or client-funded e-cash | Either trusted bandwidth auditors (an open problem) or clients pay. None has a Sybil-proof per-traffic issuance |
| TorCoin (proof-of-bandwidth) | Yes: coins are minted per circuit transfer | Assignment servers pick paths at random, plus a per-circuit mint cap. Breaks when the attacker registers many clients and relays |
| Mysterium | Testnet bounty: yes ("time x bandwidth"). Mainnet: client pays only | The bounty relied on manual abuse rules, caps and rankings, and was dropped for P2P payments on 30 Nov 2021 |
| Sentinel | Pay-as-you-go: client pays. Subscription plans: paid per hour of uptime | Health check; 20% of each payment goes to stakers, so self-dealing loses ~20% |
| BitTorrent / BTT Speed | Tit-for-tat is barter; BTT bids are paid by downloaders | No issuance tied to traffic (fixed 990 billion BTT supply, airdrops) |
| Pocket Network (Shannon), extra | Yes: mint per relay | **Burn >= mint**: mint ratio 0.975. The extra inflation layer is overcharged to the app and refunded only after KYC |
| Helium HIP-10, extra | Yes: HNT per data credit (DC) transferred | **Issuance capped 1:1 at the value of DC burned**: "at best zero-sum" |

---

##### Nym mixnet: reward sharing, network monitor, stake saturation
- **What it is:** A Sphinx-packet mixnet whose node operators are paid in NYM from a "mixmining" reserve plus user fees, with rewards shared between operators and delegators.
- **Mechanism:**
  - **Live docs, per-epoch reward:** epoch = 60 min. `node_epoch_rewards = total_epoch_reward_budget * node_performance * node_stake_saturation * (node_work_fraction + α*((node_bond_size/stake_saturation_level)/rewarded_set_size)) * 1/(1+α)`, with α = 0.3 and rewarded_set_size = 240 (60 mixnodes, 80 entry gateways, 100 exit gateways) [1].
  - **Work fraction:** `node_work_fraction = 1 / active_set_size`. "Each node gets the same proportion of work factor because of the _naive_ distribution of work." The docs say that in the final model, nodes "will get rewarded based on their layer position and the work they do (collected user tickets)" [1].
  - **Reward budget:** the Mixmining pool "emits 4,262 NYM per hour"; whatever is not distributed stays in the reserve [1].
  - **Performance** (a value from 0 to 1, averaged over 24 h):
    - Mixnodes: `stress_weight*stress_score + (1-stress_weight)*routing_score*config_score`, with stress_weight = 0.3.
    - The routing score "is measured by Nym Network Monitor which sends thousands of packages through different routes" and is the fraction of packets returned.
    - The stress test sends "1000 packets per second for 30 seconds, once every ~2 hours" (testing agent -> mixnode -> testing agent) [1].
  - **Stake saturation:** `node_total_stake / (staking_target/rewarded_set_size)`, capped at 1. The docs list a snapshot level of 259,007 NYM [1].
  - **Selection:** `active_set_selection_weight = stake_saturation * (node_performance ^ 20)` [1].
  - **Paper version [2]:** the work share ω_i is set by protocol, not measured. Active nodes get ω_i = 10/(10A+B) and reserve nodes 1/(10A+B): "the work performed by an active mix is a 10x factor larger that the work of being in reserve" (§3.4).
  - **Performance factor ρ_i in the paper:** "percentage of correctly routed packets, which we assume to be publicly available". How it is estimated is declared "beyond the scope" (§3, §3.4).
  - **Gateways** are paid from user fees for bandwidth credentials. "users who run their own gateway get in practice a discount ... (they are refunded the gateway share of the fee)". Mix nodes count each gateway's traffic and blacklist gateways that send more than they paid for (§2.2) [2].
  - **Whitepaper "proof of mixing" [3, §6.4]:** measurement messages are Sphinx packets made pseudo-randomly from a VRF over a validator random beacon. They are "indistinguishable from all other messages while they are in transit through the mixnet and are only revealed as measurement messages after the end of the epoch". Nodes commit a Merkle root of the replay tags they saw, and failing to commit means PF = 0. Overstated capacity is punished because nodes "are not able to sustain a high PF when used at their declared capacity".
- **(a)/(b)/(c):**
  - (a) **No.** Mix-node rewards do not scale with packets routed. Work is a protocol-assigned equal share, and the per-packet volume term exists only in the cost model and in the future "collected user tickets" plan [1][2].
  - (c) Instead, Nym rewards *being selected* (stake x performance^20) times *drop-free forwarding of test traffic*. The costs: a pool of new tokens (4,262 NYM/h) that is not tied to demand; a central or semi-central monitor (the live docs name the "Nym Network Monitor"/"testing agent", not the decentralised whitepaper protocol); and stake lock-up.
  - Self-traffic is useless to an operator, because extra packets earn nothing; only dropping test packets costs anything.
- **Proves / assumes:**
  - The paper [2] proves equilibria with K equal-reputation nodes and Sybil resilience. A stakeholder splitting stake into t nodes needs roughly χ ≥ t·s* − c*/R as α → ∞ (§3.5).
  - It **assumes accurate ρ_i are available on chain** and leaves the measurement method out of scope (§3, §3.4).
- **Strongest known attack / failure:**
  - The whitepaper itself names "biasing network measurements; biasing the distribution of rewards" as adversary goals [3, §threat model].
  - No incident of manipulated Nym measurement was found in: Nym docs [1], paper [2], whitepaper [3].
  - Structural weakness (my inference): the live monitor is a single operator-run testing agent. A node that can recognise monitor traffic (for example by source address) could treat it preferentially. That is the same class of attack as the TorFlow gaming below.
- **SRN should take / avoid:**
  - Take: if SRN wants to pay relays *before* demand exists, pay for **selection x measured drop rate on indistinguishable probe traffic**, not for volume. Nym's design shows this removes the incentive to self-deal.
  - Avoid: copying Nym's future "collected user tickets" plan without a burn. If tickets come from bandwidth the user paid for, and the reward per ticket from the pool exceeds the ticket price, a gateway operator profits by buying credentials for itself. This is SRN's crux in another form.
  - Note: Nym's gateway rule ("run your own gateway = refund of the gateway share") is exactly client-pays, zero-sum self-dealing.
- **Sources:**
  1. Nym Technologies, "Mixnet Rewards" (sections "Rewards Logic & Overview", "Rewards Calculation", "Node Performance Calculation", "Routing Score Calculation", "Stress Testing Score Calculation", "Stake Saturation", "Rewarded Set Selection"), nym.com/docs, https://nym.com/docs/operators/tokenomics/mixnet-rewards, accessed 2026-12-06. Verified: read primary.
  2. C. Diaz, H. Halpin, A. Kiayias, "Reward Sharing for Mixnets", Nym Technologies preprint (2021; the journal version is in MIT Cryptoeconomic Systems 2022 per secondary citation, not opened), §2.2, §3, §3.4, §3.5, https://nym.com/nym-cryptoecon-paper.pdf, accessed 2026-12-06. Verified: read primary (preprint).
  3. C. Diaz, H. Halpin, A. Kiayias, "The Nym Network: The Next Generation of Privacy Infrastructure", v1.0, 26 Feb 2021, §4 (threat model), §6.2, §6.4 "Proof of mixing", https://nym.com/nym-whitepaper.pdf, accessed 2026-12-06. Verified: read primary.

##### Orchid
- **What it is:** A VPN/onion bandwidth market on Ethereum. Providers stake OXT; clients pay providers with probabilistic nanopayments.
- **Mechanism:**
  - "Clients construct single or multi-hop onion routed circuits by selecting nodes randomly weighted on stake ... linear stake weighting in particular neutralizes sybil attacks" (abstract).
  - "Sybil Orthogonality": P(select(X) | stake = αS) = α·P(select(X) | stake = S), so splitting stake gives no advantage (§4.1).
  - Payment is lottery tickets: a payment of $X is sent as a ticket of value C·$X that wins with probability 1/C (§5.2–5.3).
  - Token: "a fixed supply of one billion units ... There is no inflation." The only extra deflation comes from penalty burns in nanopayment accounts to prevent double spends (§5.4).
  - The whitepaper criticises proof-of-bandwidth (TorCoin) because "it relies on inflation to pay nodes, lacks market driven pricing and there are additional concerns about withholding attacks" (§2.3).
- **(a)/(b)/(c):**
  - (a) Provider income is proportional to traffic, but every unit is **paid by a client from its own deposit**.
  - (b) Self-dealing is pointless because no issuance is tied to traffic. A self-dealer moves its own OXT from its escrow to itself and loses gas.
  - The traffic share itself comes from stake-weighted random selection, which volume cannot raise. **Verified:** confirmed from the primary text that there is no inflation and that selection is stake-linear.
- **Proves / assumes:**
  - Security of selection rests on the attacker's stake fraction A/S (§4.1). Economic security is "upper bounded by the economic security of Ethereum itself" (§3.2).
  - Assumes clients run their own stake-weighted selection, possibly delegated to an on-chain tree (§4.3).
- **Strongest known attack / failure:** The whitepaper's own §5.10 covers griefing, front-running and double spends of nanopayment escrow. No self-dealing attack exists because there is no issuance. No Orchid-specific incident was found in: the whitepaper; ConsenSys audit search listing (title only, not opened).
- **SRN should take / avoid:**
  - Take: client-pays with zero issuance is the clean baseline. SRN's α<b rule is "client-pays plus a net tax (b−α)" and inherits Orchid's immunity.
  - Take: if SRN weights relay selection, weight by locked stake (Sybil-orthogonal), never by settled volume. Volume-weighted selection would let self-dealing buy traffic share at cost (b−α)·X.
- **Sources:**
  4. J. S. Cannell, J. Sheek, J. Freeman, G. Hazel, J. Rodriguez-Mueller, E. Hou, B. J. Fox, S. Waterhouse, "Orchid: A Decentralized Network Routing Market", whitepaper v2.0, 18 Nov 2019, abstract, §2.3, §4.1, §5.4, https://orchid.com/whitepaper/english.pdf, accessed 2026-12-06. Verified: read primary.

##### Tor (no payments): its reasoning, the incentive proposals, and bandwidth measurement
- **What it is:** A volunteer onion-routing network. Clients pick relays with probability proportional to measured bandwidth weights. Relays are not paid.
- **Mechanism (measurement):**
  - TorFlow "receives bandwidth self-measurements from relays and also makes active measurements ... computes per-relay weights by multiplying the self-measured bandwidths by their actively measured speed relative to the average" [5, §1].
  - A relay's self-estimate is "the maximum amount of throughput it is able to sustain for any 10 second period over each of the last 5 days" [5, §1].
- **Tor's reasoning for not paying** (Jansen, Tor blog roundup, 2014) [6]:
  - "The volunteer approach has succeeded so far".
  - A reward scheme risks crowding out intrinsic motivation: "It would be tragic if the introduction of an experimental reward scheme drove away the existing participants".
  - Tokens likely "would not be worth nearly enough to compensate an operator".
  - Payments create anonymity partitions (Gold Star users, BRAIDS ticket holders, and PAR deposit timing are all distinguishable).
- **Incentive proposals and how each meets self-dealing:**
  - **Gold Star** (Ngan, Dingledine, Wallach, FC 2010, LNCS 6052 pp. 238–256 [7]): directory authorities flag relays that give good service, and their traffic gets priority. The reward is *priority*, decided by the authorities' measurements, not tokens. Self-dealing is irrelevant; the cost is anonymity, because Gold Star users form a small set [6].
  - **PAR** (Androulaki, Raykova, Srivatsan, Stavrou, Bellovin, PETS 2008, LNCS 5134 pp. 219–236 [8]): clients buy coins from a bank and spend them on relays (Peppercoin plus one-use e-cash). This is client-pays, so self-dealing is a wash. The problem is deposit-timing linkability: "A rational relay will deposit immediately ... which leads to the worst situation for anonymity" [6].
  - **BRAIDS** (Jansen, Hopper, Kim, CCS 2010 [9]): a central ticketmaster hands out free, relay-specific tickets (one client per IP per round). Relays also collect tickets from clients. Free tickets are an issuance, rationed by IP, and the central ticketmaster "unveiled the scalability problems" [6].
  - **LIRA** (Jansen, Johnson, Syverson, NDSS 2013 [10]; **correction: authors are not "Jansen, Miller, Syverson, Ford"**, those are the TEARS authors): relays get guaranteed-winning lottery guesses in proportion to bandwidth. The blog says "a secure bandwidth measurement scheme is required" and calls this "still an open research problem" [6].
  - **TEARS** (Jansen, Miller, Syverson, Ford, HotPETs 2014 [11]): "audits relays and rewards them with anonymous coins called Shallots, proportionally to bandwidth contributed".
    - The paper admits: "TEARS also relies on a secure method for auditing relays' bandwidth contributions ... we do not believe any existing design to be suitable for TEARS" (§3).
    - It floats "relays that demonstrate receipt of PriorityPasses might be entitled to additional minted Shallots" (§4.1).
    - My inference: that variant is self-dealable, because a relay can redeem its own Shallots into passes for itself. The paper does not analyse this.
- **Proves / assumes:** Every rewarded variant assumes trusted or semi-trusted bandwidth authorities. Tor's own weights assume relays do not lie much.
- **Strongest known attack / failure:**
  - **Bandwidth inflation:** "Such attacks have been demonstrated to increase the weight of a Tor relay by 89x [Thill 2014] to 177x [PeerFlow, Johnson, Jansen, Hopper, Segal, Syverson, PoPETs 2017(2)]" [5, §related work].
  - TorFlow's flaw: "it trusts relays to accurately self-report their observed capacity", and "a malicious relay can detect its measurement and throttle client traffic" [5, §1].
  - Earlier, Bauer, McCoy, Grunwald, Kohno, Sicker ("Low-Resource Routing Attacks Against Tor", WPES 2007, pp. 11–20) showed that relays exaggerating their resource claims attract a disproportionate share of circuits and can compromise anonymity [12]. Abstract-level only; no numbers verified.
  - **FlashFlow** (Traudt, Jansen, Johnson [5]) bounds the gain: a malicious relay gets "at most 1.33 times its true capacity". It measures capacity "with at least 89% accuracy, 95% of the time", covers the whole network in under 5 h with 3 measurers of 1 Gbit/s, and cuts weight error by 86% versus TorFlow in simulation (abstract).
  - FlashFlow's residual trust: a relay can lie about concurrent client traffic and "inflate its capacity estimate by a factor 1/(1 − r)" (§ security).
- **Why proof-of-bandwidth is hard:**
  - Measured bandwidth is a *physical* quantity that a trusted measurer can bound (FlashFlow: ≤1.33x). Bandwidth *delivered to clients* is a *transcript* quantity, and any client can co-sign it.
  - TorCoin's authors state the core problem exactly: a client-signed bandwidth token scheme "would be vulnerable to colluding groups of clients and relays, however, who can simply sign each other's transfer tokens without actually transferring any bandwidth" [13, §2.2].
  - Measuring capacity therefore needs trusted measurers (Tor's BWAuths, Nym's monitor). Rewarding delivered traffic needs either a client who pays (Orchid) or a burn (Pocket, Helium).
- **SRN should take / avoid:**
  - Avoid: any SRN reputation, selection weight or DHT ranking computed from settled channel volume. The Tor record (89x–177x inflation) shows that measured-volume weights attract attackers for deanonymisation, and in SRN self-dealing buys volume at only (b−α)·X.
  - Take: if SRN ever needs capacity-based rewards, FlashFlow-style active measurement by a quorum of measurers gives a *bounded* inflation factor (1.33x). It does need trusted measurers, which conflicts with SRN's no-trusted-party posture. State this trade-off explicitly.
- **Sources:**
  5. M. Traudt, R. Jansen, A. Johnson, "FlashFlow: A Secure Speed Test for Tor", arXiv:2004.09583 (v1, 20 Apr 2020), abstract, §1, security analysis, related work, https://arxiv.org/abs/2004.09583, accessed 2026-12-06. Verified: read primary (arXiv). Published venue not verified.
  6. R. Jansen, "Tor incentives research roundup: GoldStar, PAR, BRAIDS, LIRA, TEARS, and TorCoin", Tor Blog, 14 Jul 2014, https://blog.torproject.org/tor-incentives-research-roundup-goldstar-par-braids-lira-tears-and-torcoin/, accessed 2026-12-06. Verified: read primary (blog by an author of several of the schemes).
  7. T.-W. Ngan, R. Dingledine, D. S. Wallach, "Building Incentives into Tor", Financial Cryptography 2010, LNCS 6052, pp. 238–256, https://link.springer.com/doi/10.1007/978-3-642-14577-3_19, accessed 2026-12-06. Verified: bibliographic data via search results; paper not opened.
  8. E. Androulaki, M. Raykova, S. Srivatsan, A. Stavrou, S. M. Bellovin, "PAR: Payment for Anonymous Routing", PETS 2008, LNCS 5134, pp. 219–236, https://link.springer.com/doi/10.1007/978-3-540-70630-4_14, accessed 2026-12-06. Verified: abstract only (via search).
  9. R. Jansen, N. Hopper, Y. Kim, "Recruiting new Tor relays with BRAIDS", ACM CCS 2010, doi:10.1145/1866307.1866344, accessed 2026-12-06. Verified: metadata (Semantic Scholar API and FlashFlow ref [19]); paper not opened.
  10. R. Jansen, A. Johnson, P. Syverson, "LIRA: Lightweight Incentivized Routing for Anonymity", NDSS 2013, accessed 2026-12-06. Verified: metadata (Semantic Scholar API, TEARS ref 16); paper not opened.
  11. R. Jansen, A. Miller, P. Syverson, B. Ford, "From Onions to Shallots: Rewarding Tor Relays with TEARS", HotPETs 2014, abstract, §3 "Prioritizing Traffic and Auditing Bandwidth", §4.1, https://dedis.cs.yale.edu/dissent/papers/hotpets14-tears.pdf, accessed 2026-12-06. Verified: read primary.
  12. K. Bauer, D. McCoy, D. Grunwald, T. Kohno, D. Sicker, "Low-Resource Routing Attacks Against Tor", WPES 2007, pp. 11–20, https://sharif.edu/~kharrazi/courses/40817-941/reading/wpes25-bauer.pdf, accessed 2026-12-06. Verified: abstract only (search snippets; PDF download failed).

##### TorCoin / TorPath (proof-of-bandwidth altcoin)
- **What it is:** A Bitcoin-variant altcoin whose coins are minted by Tor circuits as they transfer data, with paths assigned by "assignment servers" so that the minting is verifiable.
- **Mechanism:**
  - Assignment servers (which replace directory servers) form consensus groups and run a verifiable shuffle (Neff) that assigns each client an entry, middle and exit relay. No single relay learns the whole circuit.
  - Circuit members co-sign coin minting once enough bandwidth has passed. Honest parties enforce a fixed packet rate m [13, §3].
- **(a)/(b):**
  - (a) **Yes, issuance is per unit of traffic.**
  - (b) Defence: random path assignment, so "most paths include at least one non-colluding participant"; plus "an upper bound on the number of coins each path can mint" [13, §2.2].
  - The paper's own example: "Even if half of the temporary keys in matrix M are held by colluding participants ... only 1/2^4 = 1/16 of the assigned circuits will be compromised and able to mint (a limited number of) TorCoins without performing useful work" [13, §security].
- **Proves / assumes:** The defence assumes colluders are a minority of the clients *and* relays in each group, and "a minority of assignment servers" are malicious [13, §3].
- **Strongest known attack / failure:**
  - Clients are free to register, so a self-dealer registers many clients and relays and fakes traffic to mine coins.
  - Persistent guards reduce the attacker's cost from f³ to f².
  - "it is not rational for them to refuse to sign proofs of bandwidth that have been exaggerated" [6].
  - Orchid also rejects the approach (inflation-funded, withholding attacks) [4, §2.3].
- **SRN should take / avoid:**
  - Avoid: per-traffic issuance protected only by "probably someone honest is on the path". In SRN anyone can create clients and relays, so the colluding fraction is whatever the attacker pays for. TorCoin is the direct negative precedent for SRN's crux.
  - Take: TorCoin's §2.2 sentence is the cleanest prior statement of SRN's indistinguishability premise. Cite it.
- **Sources:**
  13. M. Ghosh, M. Richardson, B. Ford, R. Jansen, "A TorPath to TorCoin: Proof-of-Bandwidth Altcoins for Compensating Relays", HotPETs 2014, §2.2, §3, Security Considerations, https://dedis.cs.yale.edu/dissent/papers/hotpets14-torpath.pdf, accessed 2026-12-06. Verified: read primary.

##### Mysterium Network
- **What it is:** A dVPN in which consumers pay exit-node operators in MYST through the Hermes payment hub (payment channels/promises on Polygon/Ethereum).
- **Mechanism:**
  - Mainnet: "Bounties are replaced by peer-to-peer payments based on supply and demand, in other words VPN consumers pay Exit node runners for their services." The last day to collect bounties was **30 Nov 2021** [14].
  - The Hermes and channel contracts are deployed on Polygon and Ethereum [15]; the payment design is in an "accountant-pattern" paper (not opened).
- **Testnet bounty (2021):**
  - Earnings were "based on the 'time x bandwidth' model, meaning the amount of data transmitted through your node and the amount of time users are connected for" [14].
  - Regional bounty (residential IPs only): capped at 80 MYST/node/month, minimum payout 5 MYST.
  - Global bounty: "the top 5 performing nodes per country", capped at 20 MYST [14].
  - Abuse criteria: "1. Multiple nodes running on the same subnet 2. Artificially producing large amounts of traffic/sessions for your node. Traffic should be natural, produced by 3rd parties, Mysterium Network's super proxy or test agent", plus "This list of abuse criteria will grow - we know hackers out there will continue to game the system" [14].
  - Monitoring: the agent "Every 24 hours ... send[s] 0.5GB of data to check your speed and connection health. Every 6 hours we attempt to connect" [16].
- **(a)/(b)/(c):**
  - Bounty: (a) **yes, volume-based**. (b) Defended only by **off-chain policing** (subnet rule, a "natural traffic" rule enforced by Mysterium, residential-IP and MaxMind geolocation checks, caps, top-N ranking). It was then abandoned.
  - Mainnet: (a) client-pays only, so self-dealing is a wash. (c) The quality check is a centrally run monitor.
- **Strongest known attack / failure:** No public write-up of a specific self-traffic exploit was found. The project's own rules show that self-generated traffic was the expected attack [14]. Searched: the documentation repo, a web search, and a Wayback attempt (rate-limited, 429).
- **SRN should take / avoid:**
  - Avoid: volume-based bounties defended by identity heuristics (IP/subnet, residential checks). They need a central referee and do not carry over to a PQ peer-to-peer network with key-only identities.
  - Take: Mysterium's own path (bounty, then pure consumer payments) is evidence that volume issuance without a burn was not sustainable.
- **Sources:**
  14. Mysterium Network, "Bounty program" (sections "MainNet migration", "Mysterium Node Bounty Programs", "Global bounty", abuse list), docs repo `content/token/bounty.md` (last commit 2021-11-17), https://github.com/mysteriumnetwork/documentation/blob/master/content/token/bounty.md, accessed 2026-12-06. Verified: read primary.
  15. Mysterium Network, payments-smart-contracts README (Hermes/channel deployments), https://github.com/mysteriumnetwork/payments-smart-contracts, accessed 2026-12-06. Verified: read primary (README only).
  16. Mysterium Network, "Service monitoring", docs repo `content/node-runners/service-monitoring.md`, https://github.com/mysteriumnetwork/documentation, accessed 2026-12-06. Verified: read primary.

##### Sentinel (dVPN on Cosmos)
- **What it is:** A dVPN protocol whose apps pay node hosts in P2P (formerly DVPN) tokens.
- **Mechanism:**
  - The "Node Revenue System, in operation since September 2023": "dVPN apps ... pay node hosts for the bandwidth their users consume". Payments arrive in two ways [17].
  - **Subscription plans:** an app owner "selects nodes from the public list and locks tokens against each node ... Payment ... is deducted for every hour of successful uptime". Entry requires passing a Health Check.
  - **Pay-as-you-go:** users pay "per gigabyte or per hour" at prices the host sets.
  - "Of every bandwidth payment, 80% goes to the node host and 20% is distributed to P2P stakers" [17].
  - Payments are "still substantially subsidized" [17].
- **(a)/(b)/(c):**
  - Subscription plans: (a) **no**. They pay **per hour of uptime after a health check**, chosen by the plan owner. The cost is a central-ish curator plus a subsidy.
  - Pay-as-you-go: (a) yes, but client-funded.
  - A self-dealer loses the 20% staker share, minus whatever it earns back as a staker. **This is a de facto per-traffic burn-like leak, b ≈ 0.2 with α = 0.**
- **Strongest known attack / failure:** None found in: the Sentinel docs earnings page. The Medium post "retroactive node rewards and restarting the node incentive program" returned 403/Cloudflare, so its content was not read.
- **SRN should take / avoid:** Take: a fixed revenue share skimmed from every payment to third parties already makes self-dealing lose money. SRN's b is the same lever, with the skim burned instead of paid to stakers.
- **Sources:**
  17. Sentinel, "Node Earnings" (sections "How the Node Revenue System works", "Pricing", "The Revenues Explained"), Sentinel Docs, https://docs.sentinel.co/dvpn-nodes/earnings, accessed 2026-12-06. Verified: read primary.

##### BitTorrent: tit-for-tat, its exploits, and BTT / BitTorrent Speed
- **What it is:** A P2P file distribution protocol. Its incentive is the reciprocal choking algorithm. BTT is a TRON token added later for paid prioritised seeding.
- **Mechanism:**
  - Cohen: choking is "a variant of tit-for-tat", seeking Pareto efficiency, with one rotating "optimistic unchoke" and anti-snubbing (§3, §3.1–3.4) [18].
  - BTT whitepaper v0.8.7 [19]: "a new set of extensions to the BitTorrent protocol, enabling users to advertise their bids within a swarm and to trade BTT in exchange for continued prioritized access to seeds".
    - Default auto-bid: `bid = (spending rate × remaining balance in BTT)/(remaining download in kilobytes)`.
    - Seeds run a uniform-price auction: "Clients would charge each unchoked bidder the rate of the highest losing bid", with payment over escrowed channels.
    - "We will create a total supply of 990,000,000,000 BTT", allocated by sale, airdrops, team and foundation.
    - "BTT will be airdropped to existing uTorrent/BitTorrent users so they can bootstrap".
- **(a)/(b)/(c):**
  - Tit-for-tat: no money, so nothing to self-deal. Its weakness is free-riding, not Sybil minting.
  - BTT Speed: (a) yes, but **paid by downloaders**, and the whitepaper describes no issuance tied to traffic, so self-dealing is a wash.
  - Secondary (TorrentFreak) says Speed users "earn BTT ... for seeding" with rewards rising with seeding time; whether any of that was protocol issuance rather than peer payment or promotional airdrop is **UNVERIFIED** [21].
- **Strongest known attack / failure:**
  - **BitTyrant** (Piatek, Isdal, Anderson, Krishnamurthy, Venkataramani, NSDI 2007): tit-for-tat "is not robust to strategic clients"; BitTyrant gives a "median 70% performance gain for a 1 Mbit client" [20].
  - **BitThief** (Locher, Moor, Schmid, Wattenhofer, "Free Riding in BitTorrent is Cheap", HotNets-V 2006): downloads without uploading by exploiting optimistic unchokes, seeders and sharing communities [22] (secondary/abstract only).
  - TorrentFreak's 2019 test found the BTT Speed boost "pretty marginal" [21] (secondary).
- **SRN should take / avoid:** Take: barter (tit-for-tat) needs no issuance but leaks to strategic clients. Paid priority (BTT bids) is client-pays and immune to self-dealing. Neither offers a template for issuance-funded relay rewards.
- **Sources:**
  18. B. Cohen, "Incentives Build Robustness in BitTorrent", 22 May 2003, §3–3.4, https://www.bittorrent.org/bittorrentecon.pdf, accessed 2026-12-06. Verified: read primary.
  19. BitTorrent Foundation, "BitTorrent (BTT) White Paper" v0.8.7, Feb 2019 (working draft), sections "Initial Balance", "Bidding Rounds", "Automatic Bidding", unchoke auction, token allocation, https://www.bittorrent.com/btt/btt-docs/BitTorrent_(BTT)_White_Paper_v0.8.7_Feb_2019.pdf, accessed 2026-12-06. Verified: read primary.
  20. M. Piatek, T. Isdal, T. Anderson, A. Krishnamurthy, A. Venkataramani, "Do Incentives Build Robustness in BitTorrent?", NSDI 2007, https://www.usenix.org/conference/nsdi-07/do-incentives-build-robustness-bittorrent, accessed 2026-12-06. Verified: read abstract only.
  21. secondary: TorrentFreak, "Magnificent BitTorrent Speed or Half-Baked Magic Beans?", 14 Jul 2019, https://torrentfreak.com/magnificent-bittorrent-speed-or-half-baked-magic-beans-190714/, accessed 2026-12-06. Verified: secondary (search snippet only).
  22. T. Locher, P. Moor, S. Schmid, R. Wattenhofer, "Free Riding in BitTorrent is Cheap", HotNets-V, Irvine, Nov 2006, https://eprints.cs.univie.ac.at/5696, accessed 2026-12-06. Verified: secondary (search snippet; full text not opened).

##### Pocket Network (Shannon): per-relay mint with burn ≥ mint (EXTRA; the closest prior instance of SRN's α<b)
- **What it is:** A decentralised RPC relay network. Applications (or gateways) stake and burn POKT for relays served by "suppliers"; the protocol mints rewards per settled relay claim.
- **Mechanism:**
  - Settlement is "Mint=Burn": the application's relay cost is burned and minted to the supplier (~79%), block proposer (~14%), DAO (~4.5%) and source owner (~2.5%). Applications "burn and do not earn" [23].
  - PIP-41 (v0.1.31; the docs date it both January and February 2026) added `mint_ratio: 0.975`: "For every 100 POKT burned when applications consume data, only 97.5 POKT is minted back as rewards ... The remaining 2.5% is never created". The docs state "The key property: **burn ≥ mint**" [23][24].
  - Separately, the optional **Global Mint** TLM adds inflation per claim. The docs identify exactly SRN's attack:
    > "A self-dealing attack is when an application leverages the inflationary nature of the tokenomics to increase its balance by sending spam traffic ... If the individual managing the Application/Gateway is the same one who is managing the Supplier and/or Service Owner, they could mint an unbounded number of new tokens for themselves by sending fake traffic."
  - Their verdict: "_Solving the above problem is non-trivial_."
  - Their fix (GMRR TLM): "Prevent self-dealing by over-charging applications [by the inflation amount], sending the excess to the DAO/PNF". The application must "show face" (KYC) and PNF must "manually approve" the reimbursement, an appeal to "Deterrence Theory". The TLM "can, theoretically, be removed if self-dealing attacks are not a concern, or if the global mint per claim governance parameter is set to zero" [25].
- **(a)/(b):** (a) **Yes, mint per relay.** (b) Permissionless: burn ≥ mint (mint ratio 0.975, the same form as α<b). Inflation above the burn is clawed back from the payer and refunded only to identified parties.
- **Strongest known attack / failure:** The self-dealing attack is described by the project itself [25]. No incident data was found (searched: the poktroll repo docs, the docs.pocket.network tokenomics pages).
- **SRN should take / avoid:**
  - Take: Pocket is an independent, deployed confirmation that the only *permissionless* fix found for per-relay issuance is burn ≥ mint. SRN should cite it as prior art and not claim the rule is new.
  - Avoid: Pocket's KYC-refund route, which SRN cannot use with key-only identities.
  - Note: with mint < burn, aggregate relay income is below user spend. Bootstrapping supply needs a separate channel that does not depend on traffic (Pocket's Global Mint; SRN's E_floor goes to miners, not relays).
- **Sources:**
  23. Pocket Network, "Tokenomics Deep Dive" (sections "Mint Allocation", "Relay Mining Burn (RMB)", "Deflation Mechanics (PIP-41)", "Key Parameters Reference"), https://docs.pocket.network/protocol/tokenomics-deep-dive/, accessed 2026-12-06. Verified: read primary.
  24. Pocket Network, "PIP-41: Deflationary Mechanics", https://docs.pocket.network/token/pip-41/, accessed 2026-12-06. Verified: read primary.
  25. Pocket Network, poktroll repo, `docusaurus/docs/3_protocol/tokenomics/5_token_logic_modules_global_mint.md` (sections "TLM: Global Mint Reimbursement Request (GMRR)", "Self Dealing Attack", "Reimbursement Request Philosophy", "Reimbursement Request Design"), last commit 2025-10-16, https://github.com/pokt-network/poktroll, accessed 2026-12-06. Verified: read primary.

##### Helium HIP-10: issuance capped at the value of data credits burned (EXTRA)
- **What it is:** A Helium Improvement Proposal (author @abhay, start date 2020/08/18) that changed how hotspots are paid for data transfer.
- **Mechanism:**
  - Data-transfer rewards become HNT "rewarded at a 1:1 rate with the value of DC delivered through that Hotspot", up to the 32.5% allocation (~1,625,000 HNT/month). The unspent remainder goes to Proof-of-Coverage.
  - Motivation: under proportional rewards "an arbitrageur is incentivized to create artificial traffic through their own Hotspots". One hotspot earned "~$21,000 of HNT from $145 of DC".
  - After the change the best case is "spend 1 HNT to earn 1 HNT", "at best zero-sum".
- **(a)/(b):** (a) yes. (b) **Issuance ≤ value burned per unit of usage (α = b, the boundary case)**, with an aggregate cap.
- **Strongest known attack / failure:** The pre-HIP-10 regime *is* the documented failure: self-dealing at roughly 145x return [26]. Post-change outcomes were not checked (see §4B).
- **SRN should take / avoid:**
  - Take: Helium is a documented real-world instance of the exact attack SRN fears, and of the fix (cap issuance at the burn).
  - SRN's strict α<b is safer than Helium's α = b. At α = b a self-dealer breaks even before fees and could still profit from any side benefit of volume (rankings, selection weight).
- **Sources:**
  26. Helium, "HIP 10: Usage-based Data Transfer Rewards", @abhay, 2020-08-18, https://github.com/helium/HIP/blob/main/0010-usage-based-data-transfer-rewards.md, accessed 2026-12-06. Verified: read primary.

##### Academic: Sybil-proof reward and reputation results (for SRN's claimed impossibility)
- **What they are:** Formal mechanism-design results on rewards or reputation when identities are free to create.
- **Babaioff, Dobzinski, Oren, Zohar, "On Bitcoin and Red Balloons" [27]:**
  - **Model:** A transaction with a fixed fee c (normalised to 1) spreads down a forest of d-ary trees. Each node may add "any number of fake identities of itself" before forwarding. Rewards are split along the authorising chain. Clones do **not** raise the chance of winning the fee: "k is the number of real nodes, fake identities do not increase the probability of winning the reward" (§1, model).
  - **Positive result:** a "hybrid" almost-uniform scheme in which, with t ≥ 14 seeds, "the only strategies that always survive iterated elimination of dominated strategies exhibit information propagation and no duplication ... the expected total sum of payments is at most 3".
  - **Impossibility (Thm 3.1):** "Suppose that H ≥ 3. There is no Sybil-proof reward scheme in which information propagation and no duplication are dominant strategy for all nodes at depth 3 or less."
  - **How close to SRN:** *Adjacent, not the same.* Their Sybils can only *re-slice* a reward pool that an honest sender funds; they **cannot manufacture the reward base** (the fee-paying transaction is exogenous). SRN's attacker creates X itself.
  - What carries over: (i) a Sybil-proofness result for propagation rewards exists only in a weak solution concept (iterated dominance), not in dominant strategies; (ii) the total paid out stays bounded relative to the exogenous fee (≤ 3 in their units).
- **Cheng & Friedman, "Sybilproof reputation mechanisms" (P2PEcon '05, pp. 128–132) [28]:**
  - Per a secondary source [29]: "Cheng and Friedman show an impossibility result for symmetric reputation mechanisms and provide a set of requirements reputation mechanisms should satisfy to be Sybil-proof". They also "show Sybil-proofness of certain asymmetric reputation mechanisms", meaning flow-based ones seeded from a trusted node.
  - Full text not opened: two mirror URLs returned HTML/404.
  - **How close to SRN:** Their "symmetric" means invariant under relabelling identities. SRN's transcript indistinguishability is a strong form of that: issuance cannot tell a Sybil cycle from an honest pair. Their escape route (asymmetric, seeded trust) has no analogue in a permissionless coin, because money is fungible. So the result *supports* SRN's premise, but it is about reputation scores, not about issuance versus burn.
- **Seuken & Parkes (2011) "On the Sybil-proofness of accounting mechanisms" (via Stannat et al. 2021) [29]:**
  - Theorem 5.1 as restated: "For every reputation mechanism that satisfies independence of disconnected agents, symmetry and single-report responsiveness there exists a passive strongly beneficial Sybil attack, in terms of work."
  - Stannat et al. (AAMAS 2021) argue this "no longer holds" once the attack edge w_i(i,j) > 0 is counted as a cost.
  - Relevance: the strongest published "you cannot reward reported work Sybil-proofly" theorem found. Even it hinges on how attack cost is defined, which is exactly the burn term in SRN.
- **Assessment of SRN's claim** ("under transcript indistinguishability, any Sybil-proof per-traffic issuance rule must satisfy issuance ≤ burn on every self-dealing cycle"):
  - **No paper found proves this statement.** The closest formal relatives are [27] (Sybil re-slicing of exogenous rewards), [28] and [29] (impossibility for symmetric reputation and accounting), and TorCoin's informal statement [13, §2.2].
  - The closest *deployed* statements are Pocket's "burn ≥ mint" with its explicit self-dealing analysis [23][25] and Helium HIP-10's "at best zero-sum" [26].
  - The proof itself looks like a short no-arbitrage argument. If issuance I(τ) is a function of the transcript τ only, and a self-dealer can produce any τ at cost burn(τ) + fees(τ), then Sybil-proofness needs I(τ) ≤ burn(τ) + fees(τ) + c_real(τ) for every producible τ.
  - **Two caveats SRN must state** (my analysis, not from a source):
    1. The bound includes on-chain open/claim fees and any real cost of moving data. If SRN channels can be advanced without moving any data (a self-dealer holds both hash-chain ends), c_real ≈ 0 and the bound is issuance ≤ burn + channel fees, not ≤ burn.
    2. The bound covers only *direct* payoff. Any side benefit of volume (reputation, selection weight, DHT rank, or mining the block that holds one's own claim and collecting tips) must also be priced, or α<b is not sufficient.
- **SRN should take / avoid:**
  - Take: frame SRN's result as a no-arbitrage lemma, and cite Babaioff et al. [27], Cheng–Friedman [28] and Seuken–Parkes [29] as related, *not* as prior proofs.
  - Take: cite Pocket [25] and Helium [26] as prior art for the rule itself.
  - Avoid: claiming novelty for "burn more than you issue per unit of usage". Pocket deployed exactly that (mint ratio 0.975) in early 2026.
- **Sources:**
  27. M. Babaioff, S. Dobzinski, S. Oren, A. Zohar, "On Bitcoin and Red Balloons", arXiv:1111.2626v2 (9 Jun 2016), §1 (model, results), §2 (hybrid scheme theorem), §3 Thm 3.1, https://arxiv.org/abs/1111.2626, accessed 2026-12-06. Verified: read primary (arXiv). The EC 2012 venue was not confirmed from an opened source.
  28. A. Cheng, E. Friedman, "Sybilproof reputation mechanisms", Proc. ACM SIGCOMM Workshop on Economics of P2P Systems (P2PEcon '05), pp. 128–132, doi:10.1145/1080192.1080202, accessed 2026-12-06. Verified: secondary (via [29] and search listings); full text not read.
  29. A. Stannat, C. U. Ileri, D. Gijswijt, J. Pouwelse, "Achieving Sybil-Proofness in Distributed Work Systems", AAMAS 2021, abstract, §2, §5 (Defs 5.1–5.3, Thm 5.1), https://archive.illc.uva.nl/AAMAS-2021/pdfs/p1263.pdf, accessed 2026-12-06. Verified: read primary (for its own claims); secondary for Cheng–Friedman and Seuken–Parkes.

---

#### Synthesis

Four patterns stop self-dealing across these systems.

1. **Client-pays only, with no traffic-linked issuance.** Used by Orchid, Mysterium mainnet, Sentinel pay-as-you-go, BTT bids, PAR, and Nym gateways ("refunded the gateway share"). Self-dealing is a transfer to yourself minus fees. It cannot fund supply before demand exists.
2. **Stake plus monitored quality, with no volume term.** Used by Nym mix nodes (stake saturation x performance^20 from monitor test packets, an equal work share, paid from the mixmining pool) and Sentinel subscription plans (hourly uptime after a health check). Self-traffic earns nothing. The cost is a trusted or semi-trusted measurer and new tokens not tied to demand.
3. **Proofs of a physical resource by trusted measurers.** Tor weights, FlashFlow (≤1.33x inflation), LIRA and TEARS. This needs trusted authorities. TorCoin tried to replace them with random path assignment and fails once the attacker can register many clients.
4. **Burn ≥ issuance per unit of usage.** Helium HIP-10 (1:1, "at best zero-sum", 2020) and Pocket Shannon (mint ratio 0.975, "burn ≥ mint", 2026; inflation above the burn is clawed back unless the payer passes KYC). Sentinel's 80/20 split acts as an implicit version with α = 0.

SRN's α<b rule is **pattern 4, in the strict form Pocket uses (mint/burn = 0.975 < 1)**. It is economically "client-pays plus a net tax of (b−α)", so it shares pattern 1's limit: relays cannot be bootstrapped from issuance before real demand exists. That job falls to E_floor, which in SRN goes to miners, not relays.

No paper found proves SRN's impossibility statement. The related theorems (Babaioff et al. 2012/2016, Cheng–Friedman 2005, Seuken–Parkes 2011) cover Sybils re-slicing an exogenous reward or reputation from a symmetric function, not the manufacture of the reward base. SRN should present its claim as a no-arbitrage lemma. Its bound must include channel fees and every side benefit of volume.

#### Not found / unverified
- **Cheng & Friedman 2005:** the exact theorem was not read; full-text mirrors failed. Its content is given only via Stannat et al. 2021.
- **Babaioff et al.:** EC 2012 venue not confirmed from an opened source (arXiv v2 read).
- **Nym:** the journal version of "Reward Sharing for Mixnets" (Cryptoeconomic Systems 2022) was not opened; the Nym-hosted preprint was read. Whether the live monitor is distinguishable from user traffic (source IP) is not documented in [1]; my inference only.
- **Tor papers:** Gold Star (FC 2010), PAR (PETS 2008), BRAIDS (CCS 2010) and LIRA (NDSS 2013) were checked only for bibliography and abstracts, plus the Tor blog's descriptions. Their full texts were not read.
- **Requested LIRA authorship ("Jansen, Miller, Syverson, Ford") is wrong.** LIRA is Jansen, Johnson, Syverson; Jansen, Miller, Syverson, Ford is TEARS.
- **"TEARS (Jansen, Johnson, Syverson?)":** the actual authors are Jansen, Miller, Syverson, Ford (verified from the PDF).
- **Bauer et al. WPES 2007:** no numbers verified; the PDF download failed and only abstract-level snippets were read.
- **FlashFlow:** published venue not verified (read arXiv v1).
- **BitTorrent Speed:** whether "earn BTT for seeding" involved any protocol issuance, as opposed to peer payments or promotions, is UNVERIFIED. BTT's later status was not checked.
- **Mysterium:** no documented case of self-traffic exploitation was found. The Hermes fee structure and the accountant-pattern paper were not read. Post-2021 reward programmes (if any) were not checked.
- **Sentinel:** the Medium post on retroactive node rewards / node incentive programme was blocked (403). Its reward formula and any anti-gaming rules are UNVERIFIED.
- **"Moneta", "XPay", "Bitcoin-based Tor incentives", "SpeedyMurmurs":** not searched within budget. No verified relay-incentive content to report, and none are cited.
- **No paper found proving "Sybil-proof per-traffic issuance ⇒ issuance ≤ burn".** Searched: Babaioff et al., the Cheng–Friedman secondary, Stannat et al. (with Seuken–Parkes), TorCoin, and the Tor incentives roundup.

#### Top claims for SRN
1. Every deployed per-traffic issuance scheme found was either gamed by self-dealing (Helium: ~$21,000 HNT earned from $145 of DC) or capped issuance at or below the burn (Helium 1:1; Pocket mint ratio 0.975, "burn ≥ mint") [25][26][23].
2. Pocket Network's own docs describe SRN's exact attack ("mint an unbounded number of new tokens for themselves by sending fake traffic") and call it "non-trivial". Their only non-KYC answer is burn ≥ mint, so SRN's α<b is prior art, not new [25][23].
3. TorCoin's authors stated SRN's indistinguishability premise in 2014: colluding clients and relays "can simply sign each other's transfer tokens without actually transferring any bandwidth". Random path assignment only rate-limits this when the attacker cannot create clients cheaply [13][6].
4. Nym avoids self-dealing by *not* paying for volume: rewards = pool x stake saturation x performance on monitor test packets x an equal work share [1][2]. This is the template if SRN ever wants to subsidise relays before demand exists.
5. Selection or reputation weights derived from volume or self-reports have been inflated 89x–177x in Tor; FlashFlow bounds this to 1.33x only with trusted measurers. SRN must keep settled volume out of path selection and reputation, or self-dealing buys influence at (b−α)·X [5].
6. The known formal results (Babaioff et al. Thm 3.1; Cheng–Friedman; Seuken–Parkes) are adjacent but do not prove SRN's issuance ≤ burn claim. SRN's bound must also include channel fees and every side benefit of volume [27][28][29].

### 4B. DePIN and usage-reward systems (Helium, Pocket, Filecoin, NFT marketplaces, Theta, Render)

Research pass C2. All sources accessed 2026-12-06. Source numbers are global across this file so that "Top claims" can cite them.

Question asked of every system: (a) does the reward depend on usage the operator could generate itself? (b) what stops wash usage? (c) what actually happened?

One-line answer: every system that paid a **fixed or pre-set pool split pro-rata by self-reportable usage** was wash-farmed (Helium data credits in 2020, LooksRare/X2Y2/Rarible in 2022, Filecoin Plus 2021-2026). The systems that fixed it moved to **per-unit issuance bounded by the user's own burn**: Helium HIP 10 (issuance = burn, "at best a zero-sum activity", 2020) and Pocket Network Shannon + PIP-41 (mint = 0.975 x burn, 2025-2026). Pocket is the closest prior art to SRN's `alpha < b` rule. Several of them still fell back on permissioned payers or off-chain governance as well.

---

##### Helium — Proof-of-Coverage, Data Credits, HIP 10 data-transfer rewards (PRIORITY)
- **What it is:** LoRaWAN (IOT) and later cellular/Wi-Fi (MOBILE) hotspot network. HNT is issued on a schedule. Users burn HNT into non-transferable Data Credits (DC) to pay for packets, and hotspots earn tokens for Proof-of-Coverage (PoC) and for carrying data.
- **Mechanism:**
  - DC peg: "One Data Credit equals $0.00001 USD". Billing is "in 24-byte increments of the LoRaWAN frame size". "DCs are only generated through the conversion of HNT", and "DCs are not transferable once created" [1].
  - **Before HIP 10 (to Aug 2020):** 32.5% of the ~5M HNT/month issuance (1,625,000 HNT) went to the "Data Credits" bucket **regardless of how much data was transferred**. It was split pro-rata by DC carried [2, "Overview" table].
  - **HIP 10 (start 2020/08/18, status Deployed [3]):** "issue _up to_ 32.5%". HNT is paid "at a 1:1 rate with the value of DC delivered through that Hotspot". When DC value exceeds the bucket, the bucket is split proportionally, and any unspent remainder goes to PoC [2, "A new scheme"]. In SRN terms this is **alpha = b** per unit of usage, with a global cap.
  - (HIP 10's worked example prints a "$0.0001 DC fixed price", but its own arithmetic, 10,000,000 DC -> 50 HNT at $2, implies $0.00001. That is a typo in the HIP [2].)
  - **HIP 20 "Net Emissions"** (Deployed): HNT burned for DC is re-minted into rewards, capped at 34.24 HNT/epoch ("1% of current issuance"), "to allow BME and Net Emissions to work in harmony" [4, "Net Emissions"]. HIP 149 gives the current cap as about 1,644 HNT/epoch [9].
  - **HIP 51 (Deployed):** HNT is split between subDAOs by a "DAO Utility Score" V x D x A, with D = max(1, sqrt(DNP DCs burned in USD)). That is a second-order reward for burned volume. The HIP's own guard reads: "if a subDAO is found to be artificially inflating core metrics ... HNT reserves can be slashed via governance" [5, "Omni Protocol PoC Incentive Model"].
  - **HIP 70 (Deployed):** moved PoC and data-transfer accounting to oracles (Entropy, Ingest, Verifier and Rewards oracles) operated off-chain [6, "Summary", "Implementing Proof-of-Coverage Oracles"].
- **Proves / assumes:** HIP 10 makes direct self-dealing at best break-even. That assumes (i) the reward rate per DC is exactly its HNT value at the oracle price, (ii) no other reward stream (PoC, subDAO share) is boosted by the same burn, and (iii) the burn is paid by the operator. PoC itself assumes honest location claims and independent witnesses, which is the gameable part.
- **Strongest known attack / failure:**
  - **Data-credit wash traffic, documented in the fix itself.** HIP 10: "Token distribution ... favors gamification of rewards generation through mining Data Credits (DC). Since DC costs are fixed and the rewards are proportional, an arbitrageur is incentivized to create artificial traffic through their own Hotspots." The most extreme case "has earned approximately $21,000 worth of HNT by purchasing $145 worth of DC" [2, "Summary", "Overview"]. That is roughly a 145x return on self-paid usage under a fixed pool split pro-rata.
  - **PoC gaming:**
    - HIP 17 (Deployed) [7, "Motivation"] targets clustering: "someone could place multiple Hotspots at each of these locations and they will multiply their earnings". The dense topology earns "around 20 times the reward". The HIP itself says it "does not directly affect gaming", meaning lying about location.
    - A community on-chain vote (around block 1,180,295, about 2022-01-14) asked Nova Labs to keep a signed **denylist** of suspected gaming hotspots. Challengers drop their witness receipts. Methodology "may, or may not" be published, so as not to tip off gamers [8, README "Introduction"]. Detection here is centralized and secret.
    - HIP 53 (MOBILE, Deployed) had rate limits on mappers "to combat gaming" [10, "Oracle Operations"/mapper section].
    - HIP 125 (2024-05-20, Deployed) responded to operators who "spoof or lie about their location to earn these rewards" in boosted hexes [11, "Motivation", "Detailed Explanation"].
    - HIP 145 (Demand Sampling, status Closed) admitted that without carrier call-detail records "it becomes possible to fake results — for example, by placing multiple AT&T phones near a group of Hotspots to simulate activity" [12, "Drawbacks"].
  - **Insiders and revenue (secondary, UNVERIFIED in primary):**
    - Forbes (Sarah Emerson, 2022-09-23, "Crypto Darling Helium Promised A 'People's Network.' Instead, Its Executives Got Rich.") reportedly found that insiders mined much of early HNT. It also reported only about $92,000 of data-transfer revenue from June 2021 to Aug 2022 [13].
    - Blockworks reportedly put June 2022 data revenue at $6,651 [14].
    - Both sites returned 403. These figures come only from search-result summaries.
  - **Current state, a partial reversal of HIP 10:**
    - HIP 147 "Mobile Data Eats First" (Deployed) pays MOBILE data transfer pro-rata from a bucket, with leftovers going to PoC [15, "Detailed Explanation"].
    - The live oracle code says: "There is no cap at a hotspot's raw DC value: if the pool is larger than the value of all transferred data, rewards scale *up* to consume the pool" [16, file header; last commits 2026-07-02 "HIP-149 tracking", 2026-10-29].
    - HIP 149 (start 2026-06-02, status Approved) re-bounds this per GB:
      - Floor at 0.5x and cap at 3x the per-GB "payer rate" that Nova sets. The payer rate was cut from $0.50/GB to about $0.10/GB.
      - The floor's top-up is "capped at HNT recently burned ... The protocol never mints more than was just burned". Earnings above 3x go to veHNT stakers [9, Decision 1].
      - In SRN terms, a hotspot can earn up to **alpha = 3x** the payer's payment. This is safe only because **the payer is a permissioned carrier (Nova / MNO offload)**, not the hotspot operator.
      - HIP 149 also mints about 141M HNT over 36 months to a Nova-administered multisig. That raises the effective max supply from about 206M to about 347M [9, "Supply impact"].
- **SRN should take / avoid:**
  - Take HIP 10's per-unit rule, not a pool. Rewards per settled unit must be <= the burn the *payer* made. A fixed pool split pro-rata by usage is the exact failure mode, documented at 145x in [2]. Helium's own MOBILE code drifted back to "scale up to consume the pool" [16]. That drift happened, so SRN should make `alpha < b` a consensus invariant, not a parameter.
  - Avoid second-order volume rewards such as HIP 51's sqrt(DC burned) share or any routing or reputation weight driven by settled volume. Self-dealt volume buys them even when the direct reward is break-even [5].
  - HIP 10 is alpha = b, which is "at best, a zero-sum activity" [2, "The outcome"]. SRN's strict alpha < b is better because it leaves a margin for fees, the oracle-price lag and side rewards. Helium had to add a 7-epoch burn average and accepts a "1 to 2 weeks" lag after price moves [9]. SRN should denominate both burn and issuance in the same unit (coin) at the same height, so no price oracle sits between them.
- **Sources:**
  - [1] Helium Foundation, "Data Credits", docs.helium.com, sections "Data Credit Fundamentals", "Data Credits and IoT", https://docs.helium.com/tokens/data-credit/, accessed 2026-12-06. Verified: read primary.
  - [2] @abhay, "HIP10: Usage-based Data Transfer Rewards", github.com/helium/HIP, 2020-08-18, sections "Summary", "Overview", "A new scheme", "The outcome of the new scheme", https://github.com/helium/HIP/blob/main/0010-usage-based-data-transfer-rewards.md, accessed 2026-12-06. Verified: read primary (full text).
  - [3] Helium, HIP index README (status badges: HIP 10/15/17/20/51/53/70/83/125/147 Deployed, 145 Closed, 149 Approved), https://github.com/helium/HIP/blob/main/README.md, accessed 2026-12-06. Verified: read primary.
  - [4] @jmfayal, @tjain-mcc, @rawrmaan, "HIP-20: HNT Max Supply", 2020-11-04, section "Net Emissions", https://github.com/helium/HIP/blob/main/0020-hnt-max-supply.md, accessed 2026-12-06. Verified: read primary.
  - [5] @tjain-mcc et al., "HIP51: Helium DAO", 2022-01-26, section "Omni Protocol PoC Incentive Model", https://github.com/helium/HIP/blob/main/0051-helium-dao.md, accessed 2026-12-06. Verified: read primary (relevant sections).
  - [6] Helium Core Developers, "HIP-70: Scaling the Helium Network", 2022-08-30, sections "Summary", "Implementing Proof-of-Coverage Oracles", https://github.com/helium/HIP/blob/main/0070-scaling-helium.md, accessed 2026-12-06. Verified: read primary (grep + sections).
  - [7] "HIP 17: Hex Density-based Transmit Reward Scaling", section "Motivation", https://github.com/helium/HIP/blob/main/0017-hex-density-based-transmit-reward-scaling.md, accessed 2026-12-06. Verified: read primary (motivation).
  - [8] Nova Labs, "Denylist" README, section "Introduction", https://github.com/helium/denylist, accessed 2026-12-06. Verified: read primary.
  - [9] @madninja, @jmfayal, @ferebee, @Siegfried-B, "HIP 149: Helium Utility and Emissions Realignment", 2026-06-02, status Approved, sections "Decision 1", "Supply impact", https://github.com/helium/HIP/blob/main/0149-helium-utility-and-emissions-realignment.md, accessed 2026-12-06. Verified: read primary (relevant sections).
  - [10] Renski et al., "HIP-53: Mobile subDAO", 2022-01-04, mapper anti-gaming paragraph and "Data Transfer and Pricing Specification", https://github.com/helium/HIP/blob/main/0053-mobile-dao.md, accessed 2026-12-06. Verified: read primary (sections).
  - [11] jhella & jaym2518, "HIP 125: Temporary Anti-Gaming Measures For Boosted Hexes", 2024-05-20, sections "Motivation", "Detailed Explanation", https://github.com/helium/HIP/blob/main/0125-temporary-anti-gaming-measures-for-boosted-hexes.md, accessed 2026-12-06. Verified: read primary.
  - [12] Renski, Hiller, madninja, "HIP 145: Demand Sampling", 2025-06-23, section "Drawbacks", https://github.com/helium/HIP/blob/main/0145-demand-sampling.md, accessed 2026-12-06. Verified: read primary (sections).
  - [13] S. Emerson, "Crypto Darling Helium Promised A 'People's Network.' Instead, Its Executives Got Rich.", Forbes, 2022-09-23, https://www.forbes.com/sites/sarahemerson/2022/09/23/helium-crypto-tokens-peoples-network/, accessed 2026-12-06. Verified: secondary — page returned 403. Figures seen only in search-result summaries. UNVERIFIED.
  - [14] Blockworks, "'Where Is the Revenue?' Helium Investors Inquire", 2022, https://blockworks.com/where-is-the-revenue-helium-investors-inquire, accessed 2026-12-06. Verified: secondary — 403. UNVERIFIED.
  - [15] @ferebee, madninja, "HIP 147: Mobile Data Eats First", 2025-08-20, "Detailed Explanation", https://github.com/helium/HIP/blob/main/0147-mobile-data-eats-first.md, accessed 2026-12-06. Verified: read primary.
  - [16] Helium, oracles repo, `mobile_verifier/src/reward_shares/data_transfer.rs`, module doc comment (lines 1-18), commits ac95a3d54c (2026-07-02) and bea4a1347d (2026-10-29), https://github.com/helium/oracles/blob/main/mobile_verifier/src/reward_shares/data_transfer.rs, accessed 2026-12-06. Verified: read primary (source code).

---

##### Pocket Network (POKT) — paid-per-relay servicers, Relay Mining, Shannon Mint=Burn and PIP-41 (PRIORITY: closest analogue to SRN relays)
- **What it is:** a permissionless network of RPC "servicers" (Morse) / "suppliers" (Shannon) paid per relay served to staked "applications". It is structurally identical to SRN's relay layer: an app and a relay can be the same person.
- **Mechanism (three eras):**
  1. **Morse (mainnet to 2025): mint per relay, no per-relay burn.**
     - "For each relay served and validated, POKT is added to the next block reward". The reward per relay was the governance-set `RelaysToTokensMultiplier`.
     - Block reward split: Service Nodes 85%, block producer 5%, DAO 10%.
     - Apps paid only by staking (dilution). An "Application Burn Rate" was reserved for a future "Maturity Phase" and is not stated to have been enabled.
     - The WAGMI target cut inflation from 100% annual (Feb 2022, 0.008461 POKT/relay) in monthly steps to 50% (Jul 24, 2022, 0.001371 POKT/relay) [17, "Monetary Policy"].
     - **Issuance depended purely on relay count.**
  2. **Relay Mining (Olshansky & Rodríguez Colmeiro, arXiv 2305.10672, v1 2023-05-18, v2 2024-04-27) [18]:**
     - Proves relay *volume* scalably. Suppliers commit relays into a Sparse Merkle Sum Trie and submit claim + proof via a ClosestMerkleProof (commit-and-reveal). Only relays whose hash meets a difficulty are "mined".
     - Difficulty adapts so that claims per block stay near a target T = 10^4 (Algorithm 2).
     - Payment "involves token burning" from the app and rewarding servicers "involves token minting" (Sec. 6.6).
     - App stake rate-limits usage (Sec. 6.1).
     - The paper does **not** analyse an app colluding with its own servicer. A text search for collusion, Sybil, self-dealing or fake relays found nothing. It proves that work happened, not that the demand was genuine.
  3. **Shannon (launched June 2025) + PIP-41:**
     - The "Mint=Burn" settlement burns the app's stake in proportion to compute units consumed. Relays are USD-pegged ("1 billion CUs = $1").
     - **PIP-41 sets the mint ratio to 0.975**: "The protocol mints back 97.5% of the burned amount as rewards". The remaining 2.5% is "never created". The ratio is a DAO parameter, and the Foundation modeled values down to 0.5 [19].
     - The minted amount is split supplier 79%, proposer 14%, DAO 4.5%, source owner 2.5%, application 0%.
     - A separate "Global Mint" (`global_inflation_per_claim` = 0.000001, live value) is split supplier 80% / DAO 10% / source owner 10% [20].
     - Docs give PIP-41 activation inconsistently as "January 2026, implemented in v0.1.31" and "v0.1.31 (February 2026)" [20].
- **Proves / assumes:** Relay Mining proves the claimed relay count is backed by signed request/response pairs (random-oracle model, on-chain entropy for session assignment) [18, Sec. 6.1]. Nothing proves the app is a real third party. Shannon's economic defense is purely that mint < burn on every settlement. The 2023 v1 utility spec simply asserted: "Servicer spamming via owned app: This activity is an inflation attack which is not profitable to the attacker." That only holds when per-relay reward <= per-relay app burn [21, sec. 5.2.6]. The same spec funds servicers from `totalVolumeUsage * UsageToRewardCoefficient` and burns `AppBurnPerRelay`, which are independent governance parameters [21, sec. 3.2, 3.4.4].
- **Strongest known attack / failure:**
  - **Self-dealing was a recognised, structural Morse problem.** The DAO constitution defines the `SupportedBlockchains` whitelist as existing "to limit revenue generation capabilities to blockchains with enough traction that they would not facilitate self-dealing by Nodes (wherein they stake as an App and, due to low traction, are matched with their own Node and can thereby process fake relays)" [22, Definitions].
  - **The real fix in Morse was permissioning, not cryptography.** "As of 9/14/2023, the app stakes are permissioned and overseen by the Pocket Network Foundation for security considerations". Historically Grove (Pocket Network Inc.) was the sole gateway [23, items 1 and 3].
  - **Inflation:** relays were subsidised by "endless inflation" (Grove's Art Sabintsev, 2025-03-31, Shannon economics thread [24]). I found no quantified self-dealing incident report. The PIP-38 forum thread contains allegations that gateways/app-key holders steer relays to their own nodes; that is secondary opinion and I did not open it.
  - **The Shannon design rationale names self-dealing explicitly.** Pocket Network Foundation / Economics Committee, 2025-03-28: minting should go only to the DAO treasury because "any other recipient of the burn-mint asymmetry can result in self-dealing". RawthiL, 2025-04-01: per-service over-minting "results in self-dealing problems", and the DAO "wont enable it". msa6867, 2025-04-08, proposed "carving out 1% of the mint to go to the burn address" so that burn > mint from day one. That idea became PIP-41's 2.5% [24].
  - **Residual risks I can see (my analysis, not sourced incidents):**
    - Under 0.975, a self-dealer who is supplier + block proposer + source owner recovers at most 0.975 x (0.79 + 0.14 + 0.025) ~ 0.931 of the burn. Self-dealing is a net loss, but only a ~7% one.
    - Any off-protocol reward keyed to served volume (gateway rebates, airdrop, reputation, the nonzero Global Mint) can push it back above 1.
- **SRN should take / avoid:**
  - **Take:** Shannon + PIP-41 is direct prior art for SRN's "burn b·X, issue alpha·X, alpha < b" (here alpha/b = 0.975). SRN should cite it and should compute the inequality over the **sum of all shares a single entity can capture** from one settlement: payee + block proposer/miner + any referral or "source owner" share + any fee rebate. Pocket's split shows that this sum (0.955 of mint) is what matters, not the supplier share alone.
  - **Take:** Pocket's Foundation rule: any issuance *above* burn goes only to an accountable recipient (DAO treasury / rebates), never to a permissionless volume-weighted recipient [24]. SRN's tail emission must never be routed by relay volume.
  - **Avoid:** Morse's mint-per-relay with apps paying only by stake. It forced Pocket to permission app staking and whitelist chains [22][23], which an open agent network cannot do. Relay Mining-style proofs show volume, not genuineness [18]. Do not present SRN relay receipts as fraud-proof against self-dealing.
- **Sources:**
  - [17] Pocket Network, "Monetary Policy", pokt-network.gitbook.io (WAGMI/PUP-11-13), https://pokt-network.gitbook.io/home/learn/economics/monetary-policy, accessed 2026-12-06. Verified: read primary (via fetch summary; numbers as reported by the page).
  - [18] D. Olshansky, R. Rodríguez Colmeiro, "Relay Mining: Incentivizing Full Non-Validating Nodes Servicing All RPC Types", arXiv:2305.10672v2, 2024, Abstract, Sec. 3, 6.1, 6.5 (Alg. 2), 6.6, 8, https://arxiv.org/abs/2305.10672, accessed 2026-12-06. Verified: read primary (full text extracted and searched).
  - [19] Pocket Network, "PIP-41: Deflationary Mechanics", docs.pocket.network, https://docs.pocket.network/token/pip-41/, accessed 2026-12-06. Verified: read primary (via fetch summary with quotes).
  - [20] Pocket Network, "Tokenomics Deep Dive", docs.pocket.network (live MainNet parameter tables), https://docs.pocket.network/protocol/tokenomics-deep-dive/, accessed 2026-12-06. Verified: read primary (via fetch summary).
  - [21] Pocket Network, "Pocket 1.0 Utility Module Specification", pokt-network/pocket-network-protocol, sections 3.2 (servicer salary), 3.4.4 (Application stake burning), 5.2.6 ("Fisherman or Servicer register Applications for selfish self-dealing attacks"), https://github.com/pokt-network/pocket-network-protocol/blob/main/utility/README.md, accessed 2026-12-06. Verified: read primary.
  - [22] Pocket Network DAO, "Constitution", definition of "SupportedBlockchains", https://github.com/pokt-network/governance/blob/master/constitution/constitution.md, accessed 2026-12-06. Verified: read primary.
  - [23] pokt-network/gateway-server, "POKT primer", notes 1-3, https://github.com/pokt-network/gateway-server/blob/main/docs/pokt-primer.md, accessed 2026-12-06. Verified: read primary.
  - [24] Pocket Network Forum, "Protocol Economics Parameters for the Shannon Upgrade" (posts by PocketFoundation 2025-03-28, ArtSabintsev 2025-03-31, RawthiL 2025-04-01/04-08, msa6867 2025-04-04/04-08), https://forum.pokt.network/t/protocol-economics-parameters-for-the-shannon-upgrade/5490, accessed 2026-12-06. Verified: read primary (via fetch summary with quotes).

---

##### Filecoin — PoRep/PoSt, Filecoin Plus (verified deals, 10x QAP), and FIP-0118 "Solstice"
- **What it is:** a storage network whose consensus power is proportional to storage proven via Proof-of-Replication (sealing) and Proof-of-Spacetime.
- **Mechanism:**
  - The 2017 whitepaper defines three attacks that PoRep is built to stop: **Sybil** (claim more copies than stored), **outsourcing** (fetch on demand from others), and **generation** ("claim to be storing a large amount of data which they are instead efficiently generating on-demand using a small program") [25, Sec. 3.1-3.2].
  - Consensus: "the probability that the network elects a miner ... is proportional to their storage currently in use". This is called "useful work" if "valuable to the network, beyond securing the blockchain" [25, Sec. 6, 6.2].
  - Fisch: PoReps "cannot guarantee that the data is stored redundantly" and need rational time/space trade-offs or timing bounds. Security is stated as "epsilon-rational replication" (an epsilon-Nash notion) [26, abstract].
  - Tight PoS via stacked depth-robust graphs: no adversary passes with less than (1−epsilon)N space. ZigZag PoRep [27, abstract].
  - **Filecoin Plus:** sectors with DataCap-backed ("verified") deals got 10x quality-adjusted power (QAP) [28, Simple Summary/Motivation; 10x confirmed in the FIP text].
- **Proves / assumes:** PoRep/PoSt prove that *unique physical space* is dedicated to an encoded replica, under rational-adversary/timing assumptions [26][27]. They prove nothing about **who wants the data**. A miner storing its own random bytes satisfies every proof. "Useful" is in the name only; power tracks proven bytes, not paying customers.
- **Strongest known attack / failure:**
  - **Self-dealt "verified" deals.** Filecoin's own FIP-0118 (status Final, created 2026-07-14) says the fundamental limitation of Fil+ is "the impossibility of programmatically detecting '*useful data*'". That "forced the system to rely on an extensive human-review pipeline". It made the system "vulnerable to gaming, where high Fil+ activity does not correlate with a high volume of legitimate data in deals (i.e., fake client demand)" [28, "Change Motivation"]. Verified-sector economics were "already the norm for ~83% of the network" [28, "Incentive Considerations"].
  - **Governance evidence:** notary-governance issue #811 (2023-01-17) recommended removing six notaries (ND Labs, Newwebgroup, Gate.io, ipfscan, STCloud, Origin Storage) for awarding DataCap "without conducting thorough due diligence and raising flags for collusion". Commenters alleged VPN-masked locations and self-dealing. No removal outcome is recorded on the page [29].
  - **The fix: give up content-based rewards.**
    - FIP-0118 deprecates DataCap. Every new sector gets 10x QAP regardless of content.
    - It adds a "service stream" paid to registered **Service Orchestrators** in proportion to on-chain Filecoin Pay volume. That stream is volume-gated (w2 starts at 5% and rises 5 pp/quarter only if a USD volume target is met). The consensus share ramps from 95% to 50%, and the unallocated remainder is burned (w0 = 1 − w1 − w2) [28, Summary, "Why the volume gate and burn mechanism?"].
    - Self-dealing is explicitly *not* solved on-chain: "distinguishing genuine demand from self-dealing is an off-chain judgment assigned to SRA Governance, which can remove an Orchestrator". "Anti-self-dealing checks on the self-declared lists remain an SRA Governance audit duty" [28, Summary "Phase 1"; Sec. 2].
    - Activation (nv29, 2026-10-19) is seen only in secondary sources (Lotus v1.37.0 release notes via newreleases.io, KuCoin flash). UNVERIFIED in primary.
- **SRN should take / avoid:**
  - Avoid the Fil+ pattern: a reward multiplier for "real customer" usage that can only be verified by humans. It produced fake-client demand on most of the network [28].
  - Note that even Filecoin's 2026 replacement pays rewards by payment volume and relies on permissioned, removable orchestrators for anti-self-dealing [28]. SRN, being permissionless, needs the stronger per-settlement `alpha < b` invariant instead.
  - Sybil/generation-resistance (PoRep) and self-dealing resistance are different properties. SRN's memory-hard PoW and payment-channel proofs give the first, never the second.
- **Sources:**
  - [25] Protocol Labs, "Filecoin: A Decentralized Storage Network", 2017, Sec. 3.1 "Motivation", 3.2 "Proof-of-Replication", 6 "Useful Work Consensus", https://filecoin.io/filecoin.pdf, accessed 2026-12-06. Verified: read primary.
  - [26] B. Fisch, "PoReps: Proofs of Space on Useful Data", IACR ePrint 2018/678, abstract, https://eprint.iacr.org/2018/678, accessed 2026-12-06. Verified: read abstract only.
  - [27] B. Fisch, "Tight Proofs of Space and Replication", IACR ePrint 2018/702 (Eurocrypt 2019 per the brief; venue not confirmed on the page I read), abstract, https://eprint.iacr.org/2018/702, accessed 2026-12-06. Verified: read abstract only.
  - [28] Giacomelli, Cortes Cubero, Madoff, Mackinlay, Vagg, Morriss, "FIP-0118: (Solstice) Deprecate Fil+ and Fund Services via Block-Reward Split", status Final, created 2026-07-14, sections "Simple Summary", "Change Motivation", "Why the volume gate and burn mechanism?", Sec. 2 attribution rules, "Security Considerations", "Incentive Considerations", https://github.com/filecoin-project/FIPs/blob/master/FIPS/fip-0118.md, accessed 2026-12-06. Verified: read primary (relevant sections).
  - [29] raghavrmadya, "Modification: Recommendation for removal of notaries for abusing Filecoin Plus", filecoin-project/notary-governance issue #811, 2023-01-17, https://github.com/filecoin-project/notary-governance/issues/811, accessed 2026-12-06. Verified: read primary (via fetch summary).

---

##### NFT marketplaces with volume-based token rewards — LooksRare, Rarible, X2Y2 (cleanest "rewards per volume get self-dealt")
- **What it is:** NFT exchanges that paid a governance token daily in proportion to a user's share of trading volume.
- **Mechanism:** daily reward R_A = (a / b) x c, where a = user volume, b = total market volume, c = tokens available that day [30, Sec. VI.A, Eq. (1)]. Issuance per day is fixed and split pro-rata by self-reportable volume. Cost of a wash trade = marketplace fee + gas.
- **Proves / assumes:** nothing. It assumes trades are arm's-length.
- **Strongest known attack / failure:**
  - La Morgia, Mei, Mongardini, Nemmi (arXiv 2212.01225) studied Ethereum NFT trades up to January 2022. They found an artificial volume of $3,406,110,774 and that "exploiting the token reward systems of NFTMs is much more profitable (mean gain of successful operations is $1.055M on LooksRare), more likely to succeed (more than 80% of operations)" than price-pumping [30, Abstract].
  - Of 457 claiming wash activities on LooksRare, almost 80% ended with a positive balance [30, Sec. VI].
  - Case study: two colluding accounts traded one NFT 8 times for 5,733.884 ETH of volume in under an hour. They claimed 388,641.28 LOOKS (about $1,492,640.94), paid 114.65 ETH in LooksRare fees and 0.356 ETH in gas, and netted $1,104,722.25 [30, Sec. VII].
  - In SRN terms: reward / fee ~ 3.9x (my arithmetic from [30]: about $1.49M of LOOKS vs. 114.65 ETH x ~$3,373 ~ $0.39M of fees), so alpha >> b.
  - Secondary estimates I did not open (UNVERIFIED): CryptoSlam's ~$8.3B wash volume on LooksRare and BeInCrypto's 87% wash share (early 2022, via Decrypt). CoinGecko: wash trades were 85.0% (X2Y2) and 80.8% (LooksRare) of unadjusted volume in Feb 2023. Chainalysis: 110 profitable wash-trading addresses with $8.9M profit (2022 Crypto Crime Report, via Cointelegraph).
- **SRN should take / avoid:**
  - Use this as the canonical warning: **fixed issuance split pro-rata by volume is self-dealt to near-saturation** once reward per unit of volume exceeds the fee per unit [30].
  - With alpha < b, an SRN self-dealer's expected return is negative regardless of the pool size. That is the property LooksRare lacked.
- **Sources:**
  - [30] M. La Morgia, A. Mei, A. M. Mongardini, E. N. Nemmi, "A Game of NFTs: Characterizing NFT Wash Trading in the Ethereum Blockchain", arXiv:2212.01225v3, 2022, Abstract, Sec. VI.A Eq. (1)-(2), Sec. VI results, Sec. VII case study, https://arxiv.org/abs/2212.01225, accessed 2026-12-06. Verified: read primary. Note: the paper prints the total gain as "$416,652M", an evident unit typo; not used here.

---

##### Theta Network — Edge Node / relay rewards
- **What it is:** a video delivery network where viewers' and edge nodes cache and relay stream segments for TFUEL (originally "Gamma").
- **Mechanism (whitepaper v2.0, 2018-11-11):**
  - Relayers are paid by **viewers** through an off-chain "Resource Oriented Micropayment Pool" with slashable collateral, so that "the net return of a double spend is always negative" [31, "Resource Oriented Micropayment Pool", "Double Spending Detection and Penalty Analysis"].
  - **New issuance is not tied to relay volume.** Gamma supply grows by a target 5%/yr paid to validators and guardians "proportionally according to the number of Theta tokens they have staked". Gamma used as smart-contract gas is burned [31, "Gamma Token Supply and Mechanics"].
- **Proves / assumes:** the pool prevents payer double-spend. It does not, and need not, prevent self-relay, because a self-relayer only moves its own money.
- **Strongest known attack / failure:** none found in the whitepaper. How Edge Node TFUEL rewards are computed in production (who funds them, any anti-fraud) is UNVERIFIED: docs.thetatoken.org returned 403. Search results (Binance Research, Theta Medium) only say nodes "earn TFUEL for every video stream they relay" and that beta earnings were paid monthly, with no formula.
- **SRN should take / avoid:** Theta's whitepaper design is self-dealing-safe for the same reason as alpha = 0: relay income comes only from payer transfers. If SRN wants a relay subsidy, Theta is the baseline that shows a subsidy is optional.
- **Sources:**
  - [31] Theta Labs, "Theta Network: A Decentralized Video Delivery and Streaming Network Powered by a New Blockchain", whitepaper v2.0, 2018-11-11, sections as named, https://s3.us-east-2.amazonaws.com/assets.thetatoken.org/Theta-white-paper-latest.pdf, accessed 2026-12-06. Verified: read primary.

---

##### Render Network — burn-and-mint equilibrium (RNP-001 / RNP-006)
- **What it is:** a GPU rendering marketplace. Creators burn RENDER for USD-valued credits, and node operators are paid in work credits plus emissions.
- **Mechanism:**
  - RNP-001 (Shayon Sengupta, 06-09-2022, "Approved and on the Roadmap"): "Independently of the amount of work that is processed, the network would mint RNDR tokens ... over some epoch. These tokens would be distributed to node operators pro-rata work completed". It explicitly cites Helium's BME. Net emissions recycle burned tokens, "capped at some percentage of current issuance" [32].
  - RNP-006 computes a node's "Share of Compute Work Completed" A_i = 0.1 + 0.9·r_i / max(r_j), "a ratio of the total amount earned running the node" [33].
- **Proves / assumes:** that job assignment is not chosen by the operator, and/or that operators are vetted (node tiers, reputation). This is a fixed emission pool split by earned work, structurally the LooksRare shape.
- **Strongest known attack / failure:** none found in: RNP-001, RNP-006, search results. I did not establish whether a node operator can submit and route jobs to itself (UNVERIFIED).
- **SRN should take / avoid:** avoid "fixed emission x share of work earned". It is profitable to self-deal whenever the emission per unit of earned work exceeds the burn per unit, unless routing is out of the operator's control.
- **Sources:**
  - [32] S. Sengupta, "RNP 001: Burn-and-Mint Equilibrium", rendernetwork/RNPs, 2022, "Overview" and net-emissions section, https://github.com/rendernetwork/RNPs/blob/main/RNP-001.md, accessed 2026-12-06. Verified: read primary (sections).
  - [33] "RNP-006: Solana Upgrade and Emission Schedule", rendernetwork/RNPs, 2023-11-02, "Share of Compute Work Completed", https://github.com/rendernetwork/RNPs/blob/main/RNP-006.md, accessed 2026-12-06. Verified: read primary (section).

---

#### Synthesis: which systems tied issuance to usage, what happened, and prior "issuance <= burn per unit"

| System | Reward depends on self-generable usage? | Shape | What stops wash usage | What happened |
|---|---|---|---|---|
| Helium pre-HIP 10 (to Aug 2020) | Yes (DC you buy yourself) | Fixed 32.5% pool pro-rata by DC | Nothing | $145 of DC -> ~$21,000 HNT [2] |
| Helium HIP 10 (2020-) | Yes | Per-unit, issuance = burn (alpha = b), capped by bucket | Break-even economics | "at best, a zero-sum activity" [2]. Deployed [3] |
| Helium PoC (2019-) | Partly (location/witness claims) | Pool by coverage | HIP 17 density scaling, secret denylist, oracles, anti-gaming HIPs | Persistent spoofing; centralised detection [7][8][11][12] |
| Helium MOBILE now (HIP 147/149) | Data paid by permissioned carrier (Nova/MNO) | Pool pro-rata, "scale up" uncapped by DC [16]; then 0.5x-3x payer-rate band; top-up <= recent burn | **Permissioned payer** | Approved 2026 [9] |
| Pocket Morse (2020-2025) | Yes (stake an app, relay to own node) | Mint per relay, no burn | Whitelisted chains; Foundation-permissioned app stakes (2023) | Self-dealing named in the constitution [22]; inflation-subsidised relays [24] |
| Pocket Shannon + PIP-41 (2025-26) | Yes | Per settlement: burn X, mint 0.975X split 79/14/4.5/2.5 | **mint < burn**; supply above burn only to DAO | Live; burn ~ mint "nearly balanced" per docs search summary (UNVERIFIED number) [19][20][24] |
| Filecoin Plus (2020-2026) | Yes (be your own client) | 10x QAP multiplier | Human notaries/allocators | "fake client demand"; ~83% of network at verified levels; deprecated [28][29] |
| Filecoin FIP-0118 (2026) | Yes (pay yourself via Filecoin Pay) | Volume-gated stream to orchestrators | Permissioned orchestrators + off-chain audit; unallocated share burned | Final; too new to judge [28] |
| LooksRare/Rarible/X2Y2 (2022) | Yes | Fixed daily pool pro-rata by volume | Fee only (~2%) | >80% of reward-claiming wash ops profitable; mean gain $1.055M [30] |
| Theta (whitepaper) | No (issuance by stake) | Relays paid by viewers only | n/a | No issue found [31] |

**Prior instances of "issuance <= burn per unit of usage":**
1. **Helium HIP 10 (Aug 2020):** issuance = burn (1:1), explicitly to kill self-dealt DC traffic. This is the weak-inequality version [2].
2. **Pocket Shannon Mint=Burn (June 2025), then PIP-41 mint ratio 0.975 (early 2026):** strict issuance < burn per settlement. The Foundation stated the self-dealing rationale in writing [19][24]. This is the direct precedent for SRN's alpha < b.
3. **Helium HIP 149 (2026):** re-emission top-up capped at "HNT recently burned". But per-GB rewards may reach 3x what the payer pays, which is safe only because payers are permissioned [9].
4. **Filecoin FIP-0118:** burns whatever service share is not earned. But it rewards volume, not per-unit, and leaves self-dealing to governance [28].

**What SRN should take from this area:**
- The inequality has to hold for the self-dealer's **total capture**: payee share + miner/proposer share (an SRN relay operator can also mine the block containing its claim, collecting tips and, if any, fee rebates) + any side reward keyed to volume (reputation, DHT/routing priority, airdrops). Pocket's split shows how the shares add up [20].
- Issuance and burn should be in the same unit at the same height. Helium needed oracles, a 7-epoch burn average and a price-lag caveat [9].
- Every project that tried to *detect* genuine demand ended up with humans: the denylist [8], Fil+ notaries [28][29], Pocket's permissioned apps [23], FIP-0118's SRA Governance [28]. That is incompatible with SRN's no-CA, permissionless stance, so the economic invariant is the only defense that matches SRN's model.
- Consequence SRN must accept: with alpha < b, the relay subsidy can never exceed what real users burn. It cannot bootstrap relays ahead of demand. Helium (PoC rewards) and Pocket (DAO-run rebates) bootstrapped through separate, non-volume-keyed or accountable channels [2][24].

#### Not found / unverified
- Forbes (Emerson, 2022-09-23) and Blockworks Helium revenue figures ($92,000 Jun 2021-Aug 2022; $6,651 June 2022) and insider-mining shares: both pages returned 403. Seen only in search-result summaries. UNVERIFIED.
- HIP 15 (beaconing) and HIP 83 (first-to-witness; downloaded, summary read) were not material to self-dealing beyond what is noted. No HIP specifically capping "data-credit rewards" beyond HIP 10 was found before HIP 149.
- Helium "data transfer" wash incidents after HIP 10: none found in the HIPs I read. Possible MOBILE self-offload by a hotspot owner on a flat-rate plan (the carrier pays per GB, the owner's marginal cost could be ~0, reward up to 3x payer rate): my inference, not a documented incident. UNVERIFIED.
- Pocket: a quantified Morse self-dealing incident report (amounts, addresses) was not found. The PIP-38 forum thread with allegations about gateways steering relays was not opened. The exact semantics of `global_inflation_per_claim = 0.000001` (fraction of the claim vs absolute) were not confirmed. The "burn and mint nearly balanced" statement came only from a search summary.
- Filecoin nv29/Solstice activation date (2026-10-19) and the "75% cut in new supply" figure: secondary only (Lotus release notes via newreleases.io, KuCoin, cryptobriefing). UNVERIFIED in primary.
- Chainalysis Crypto Crime Report 2022/2023 wash-trading sections: primary not opened. Only secondary coverage (Cointelegraph) was seen. CryptoSlam, CoinGecko and DappRadar LooksRare/X2Y2 percentages: secondary, not opened. UNVERIFIED.
- Blur incentive/points farming: not researched (budget). UNVERIFIED.
- Akash: not researched (budget). UNVERIFIED.
- Theta Edge Network production reward formula and anti-fraud: docs.thetatoken.org returned 403. UNVERIFIED.
- Render: whether operators can route jobs to themselves, and any self-dealing incidents: not found.
- Fisch "Tight Proofs of Space and Replication" Eurocrypt 2019 venue: not confirmed on the ePrint page I read.

#### Top claims for SRN
1. Pocket Network Shannon is direct prior art for SRN's rule: apps' stake is burned per settlement and only 97.5% is re-minted (PIP-41). The Foundation wrote that any recipient of burn-mint asymmetry "can result in self-dealing". [19][20][24]
2. Helium's HIP 10 (2020) moved data rewards from a fixed pool to 1:1 with burned DC because operators sent "artificial traffic through their own Hotspots". One hotspot turned $145 of DC into ~$21,000 of HNT. Issuance = burn is "at best, a zero-sum activity". [2][3]
3. A fixed issuance pool split pro-rata by self-reportable volume gets wash-farmed: on LooksRare, >80% of reward-claiming wash operations were profitable, with a mean gain of $1.055M. [30]
4. Proofs of work done (Relay Mining's Merkle Sum Tries, Filecoin's PoRep/PoSt) prove volume or space, not genuine demand. Filecoin now says detecting "useful data" is impossible and hands anti-self-dealing to off-chain governance. [18][25][28]
5. Without an economic invariant, every project fell back to permissioning or secret central detection: Pocket's Foundation-permissioned app stakes, Helium's denylist, Fil+ notaries. That is incompatible with SRN's no-CA model. [8][22][23][28]
6. The alpha < b check must cover everything one entity captures from a settlement (payee + proposer/miner + referral shares + volume-keyed side rewards). Pocket's split recovers about 0.931 of the burn for an entity holding every role, and second-order volume metrics (Helium HIP 51 subDAO share) stay gameable. [5][20]

---

## 5. Proof of work under quantum attack; memory-hard and useful work; selfish mining; double-spend math (item 5)

Research pass D1. Access date for every source: 2026-12-06.
Source numbers [n] are global across this file; the full list is at the end, under "## Sources (global list)".
Text marked **SRN analysis** is my own reasoning built on the cited sources. No paper states it.

---

#### 1. Grover search and its optimality (Grover 1996; BBBV 1997; Zalka 1999), including parallel search
- **What it is:** A quantum algorithm that finds a marked item among N unstructured items with O(√N) oracle queries, plus matching lower bounds showing nothing generic does better. Zalka adds a parallel lower bound: S quantum machines buy only a √S speedup.
- **Mechanism:**
  - Grover repeats a 4-step iteration (phase-flip the marked item, Hadamard, flip about |0>, Hadamard) about (π/4)√N times, starting from the uniform superposition. It finds the item in O(√N) steps, "within a small constant factor of the fastest possible quantum mechanical algorithm" ([1] Summary; [3] §1).
  - A classical search needs N/2 lookups on average ([1] Summary).
  - Grover still works when the number of solutions is unknown, or when there are none (BBHT98, as cited in [5] §III.A).
- **Proves / assumes:**
  - BBBV: "relative to an oracle chosen uniformly at random, with probability 1, the class NP cannot be solved on a quantum Turing machine in time o(2^{n/2})". The bound is tight because of Grover ([2] Abstract).
  - For a random permutation oracle, NP ∩ co-NP cannot be solved in o(2^{n/3}) ([2] Abstract).
  - These are black-box (oracle) results. They say nothing about structured problems ([2] §1: "no black-box approach").
  - Zalka: "for any number of oracle lookups up to about π/4·√N, Grover's quantum searching algorithm gives the maximal possible probability of finding the desired element". So Grover is exactly optimal, not just asymptotically ([3] Abstract, §1).
  - Zalka on parallel search: "quantum searching cannot be parallelized better than by assigning different parts of the search space to independent quantum computers" ([3] Abstract).
    - §4, eq. (26): with S oracles queried T times, Σ_y |φ_T − φ_T^y|² ≤ S·4T². So "to get a certain success probability we can gain only a factor of √S in T by using S oracles".
    - S machines running for T steps therefore search a space of only O(S·T²), not O(S²T²) ([3] §1, §4).
  - Aggarwal et al. give the concrete constant for d parallel quantum miners: expected time τ_d = 0.39·τ/√d and effective hash rate h_{QC,d} = 2.56·h_QC·√d. The constant comes from Gingrich–Williams–Cerf, Phys. Rev. A 61(5):052313 (2000) ([5] §III.A; [4] secondary, cited in [5]).
- **Strongest known attack / failure:** None against the bound; it is a proven lower bound in the query model. It does not limit structured, non-black-box attacks on a specific PoW function. Shor-type algorithms are the reminder that structure can be exploited ([5] §III.B).
- **SRN should take / avoid:**
  - Take: treat a √(number of attempts) query speedup as the floor of what a quantum miner gets on any hashcash-style outer search. That includes the target check SRN applies on top of the Cuckoo cycle. A memory-hard inner function does not remove that factor (see §6).
  - Take: quantum mining power scales as √(machines), not linearly ([3] §4, [5] §III.A). An honest-majority analysis that adds quantum "hashrate" linearly is wrong. Model a quantum miner's rate as √d times the single-machine rate.
  - Avoid: claiming SRN's PoW is "Grover-immune". The defensible claim is that Grover gives at most a √A query speedup over A graph attempts, and each query costs a coherent evaluation of the whole memory-hard instance.
- **Sources:** [1], [2], [3], [4], [5]

#### 2. Aggarwal, Brennen, Lee, Santha, Tomamichel, "Quantum attacks on Bitcoin, and how to protect against them" (Ledger 3, 2018)
- **What it is:** The standard quantitative estimate of quantum advantage against Bitcoin's PoW (Grover on double SHA-256) and against its ECDSA signatures (Shor). It also proposes Momentum, a collision-based PoW, as more quantum-resistant.
- **Mechanism (PoW estimate, §III.A), model-based:**
  - **Grover cost.** The number of oracle calls is #O = (π/4)√(10·N/t) = π·2^14·√(10·D), with N = 2^256 and difficulty D = 2^224/t.
  - **Gates per call.** One oracle call is a reversible circuit for 2×SHA-256, computed then uncomputed, plus the inversion about the mean. The T-gate count is 474,168 per oracle call (from [SFL+13]), and the T-gates parallelize only "by roughly a factor of three". The T-depth per call is 297,784, so the cycles per call are #G = 297,784 × c_τ(D, p_g).
  - **Qubits.** The Grover miner needs 2,402 logical qubits, independent of difficulty.
  - **Effective hash rate.** h_QC = 0.28·s·√D / c_τ(D, p_g), so it grows as the square root of difficulty.
  - **Error correction.** The surface code is assumed, with magic-state distillation the dominant time cost (Table III, Appendix A).
- **Proves / assumes (exact numbers):**
  - **Abstract:** Bitcoin's PoW "is relatively resistant to substantial speedup by quantum computers in the next 10 years, mainly because specialized ASIC miners are extremely fast compared to the estimated clock speed of near-term quantum computers." ECDSA "could be completely broken by a quantum computer as early as 2027, by the most optimistic estimates." ([5] Abstract)
  - **Near-term numbers (§III.A):** clock s = 66.7 MHz, p_g = 5×10⁻⁴, D = 10¹². This gives c_τ = 538.6 and c_nQ = 1810.7, an effective h_QC = 13.8 GH/s, and n_Q = 4.4×10⁶ physical qubits. That is "more than one thousand times slower than off the shelf ASIC devices which achieve hash rates of 14TH/s" (AntMiner S9).
  - **Optimistic future (Appendix A):** the oracle depth is 2,142,094 = 4×528,768 + 2×13,511, assuming no error-correction time penalty. This gives h_QC = 0.04·s·√D, with gates "∼50 GHz" possible. Gate speeds up to 100 GHz "could allow quantum computers to solve the PoW about 100 times faster than current technology", but this is "unlikely in the next decade".
  - **Fig. 2 projection:** "Prior to 2028 (in the more optimistic estimate) there will not be any quantum computer with sufficiently many qubits to implement the Grover algorithm". Once one exists, "a single quantum computer will not have majority hashing power".
  - **Side attack:** at D = 10¹³ and s = 50 GHz, 20 quantum machines in parallel hold 0.1% of the network's hashing power. That is enough for a pool-bribery attack that "would reduce pool revenue by 10%" ([5] §III.A, citing [VTL17]).
  - **Signatures (§III.B):**
    - Breaking the secp256k1 ECDLP takes 1.28×10¹¹ Toffoli gates (depth 1.16×10¹¹) and 2,334 logical qubits.
    - At p_g = 5×10⁻⁴ and 66.6 MHz: c_τ = 291.7 and c_nQ = 735.3, giving 6.49 days on 1.7×10⁶ physical qubits.
    - At 10 GHz and p_g = 10⁻⁵: 30 minutes on 485,550 qubits.
    - Fig. 4: under 10 minutes (600 s, Bitcoin's block time) "as early as 2027".
    - The attack they call most serious is item (3): stealing an unconfirmed transaction after its public key is broadcast.
  - **Countermeasure 1, alternative PoW (§IV.A):**
    - They require three properties: (1) adjustable difficulty, (2) asymmetry, (3) no quantum advantage.
    - They name Momentum [Lar14], Cuckoo Cycle [Tro15] and Equihash [BK17] as "good candidates for a more quantum resistant proof-of-work", but analyse only Momentum.
    - Momentum: find H, a, b with h₁(H‖a‖b) ≤ t and h₂(H‖a) = h₂(H‖b). The best classical time is T = √(2^{n+ℓ}/t), with memory of the same size.
    - The quantum lower bound is √m·|S|^{2/3}, from the Aaronson–Shi collision bound and BBBV, which is tight via Ambainis' algorithm. The fastest quantum algorithm is therefore "at least T^{2/3}, which is substantially larger than T^{1/2}".
  - **Countermeasure 2, signatures (§IV.B, Table II):** they compare PQ signature sizes. They conclude that "the only reasonable options are hash and lattice based schemes", and they warn against BLISS because of side channels (key recovered after about 6,000 signatures [PBY17]).
  - **Assumptions:** random-oracle model; the surface code; superconducting-qubit roadmaps (Appendices B–C); a 2017 network difficulty. All are model-based projections.
- **Strongest known attack / failure:**
  - The authors list ways their estimates could be too pessimistic about quantum computers: codes with transversal non-Clifford gates, measurement-free error correction, better circuits, Kaliski's parallelisable DLP algorithm (§III.C).
  - Classical problem with their recommended Momentum: Tromp notes that the "golden collision" technique cuts Momentum's memory q-fold for only a √q runtime increase, "effectively breaking the scheme" ([9] §1).
  - Later ECDLP resource estimates exist but were not checked here.
- **SRN should take / avoid:**
  - Take: SRN already uses ML-DSA/SLH-DSA, so it avoids the main risk Aggarwal ranks first, which is signatures.
  - Take: the PoW risk is a slow, sub-ASIC quantum hash rate that grows as √D. A quantum miner's share of a classical network therefore falls as the network grows (**SRN analysis:** h_QC/H_net ∝ √D/D = 1/√D).
  - Take: Aggarwal's three properties for a PoW (adjustable, asymmetric, no quantum advantage) as SRN's acceptance criteria.
  - Avoid: citing Aggarwal for "Cuckoo Cycle is quantum resistant". They only list it as a candidate.
- **Sources:** [5] (read primary, arXiv v1, sections as cited), [9]

#### 3. Sattath, "On the insecurity of quantum Bitcoin mining", and Lee–Ray–Santha, "Strategies for quantum races"
- **What it is:** Grover mining breaks the progress-free (memoryless) property of PoW, which predicts more forks.
- **Mechanism:**
  - A Grover miner's success probability grows quadratically with the number of iterations applied, and the miner "does not have to choose how many iterations to apply in advance."
  - When a competitor's block arrives, the best response is to stop and measure at once. Sattath calls this the "aggressive" strategy.
  - All quantum miners then measure at about the same moment, so block-finding times become strongly correlated. This raises the stale (fork) rate ([6] Abstract, Algorithm 1).
  - In a simplistic synchronous model where all miners measure at time t, the stale rate is "≈ 5% for t = 1 minute and 50% for t ≈ 7.96 minutes" ([6] Fig. 1 and text).
- **Proves / assumes:**
  - The work is a model and a conjecture, not a full equilibrium analysis. Open Problem 1 conjectures that every Nash equilibrium that allows aggressive strategies has stale rate Ω(1).
  - Proposed countermeasure: change the tie-break rule to favour the block that minimises (receive time + |receive time − header timestamp|). The timestamp must be fixed before the Grover iterations start ([6] Intro, "A countermeasure to the aggressive strategy").
  - Lee, Ray and Santha (ITCS 2019, LIPIcs 124, 51:1–51:21; arXiv 1809.03671) assume only the "peaceful" strategy is used. Under that assumption the fork probability goes to 0 as hashing power grows, in the "stingy" quantum race (Thms 8 and 27, as summarised in [6]), and the same strategy is an approximate Nash equilibrium in the non-stingy race ([6] §"Open Problem 1", citing [LRS19]; [7] secondary).
- **Strongest known attack / failure:** In Sattath's Appendix B, a first countermeasure attempt turned out to have a vulnerability ([6] Structure). No deployed system has tested the tie-break fix.
- **SRN should take / avoid:**
  - Take: SRN's security analysis must not assume that block arrivals are Poisson once quantum miners exist. Fork-rate assumptions (Δ_net vs τ) need a quantum term.
  - Take: consider Sattath's timestamp-aware tie-breaking in SRN's fork-choice rule. It is cheap to add.
  - Take (**SRN analysis**): Cuckoo attempts are discrete (one graph = one attempt, seconds long). That limits but does not remove the "measure early" option, because a Grover search over many graphs is still interruptible.
- **Sources:** [6] (read primary, arXiv v4), [7] (secondary: reference entry and summary in [6])

#### 4. Stewart, Ilie, Zamyatin, Werner, Torshizi, Knottenbelt, "Committing to quantum resistance" (R. Soc. Open Sci. 5:180410, 2018)
- **What it is:** A soft-fork migration path for moving coins from ECDSA outputs to quantum-resistant outputs, which works even after ECDSA is broken.
- **Mechanism:**
  1. **Commit:** publish H(pk ‖ pk_QR), proposed as an OP_RETURN output.
  2. **Delay:** wait. They propose requiring commitments to be "older than six months", to resist reorganizations.
  3. **Reveal:** disclose pk and pk_QR with a Merkle proof that the commitment exists and is old enough, signed with the quantum-resistant key.
  - Declaring the delay only at reveal time is unsafe: an attacker could derive sk, reorg, and commit first ([8], via PMC full text).
- **Proves / assumes:** Honest majority of hash power over the delay window. The authors concede that an adversary able to rewind more than the delay is a "catastrophic" case, and that the optimal delay is open ([8]).
- **Strongest known attack / failure:** A deep reorg beyond the delay; the authors note a possible "sweet-spot" of shorter reorgs ([8]).
- **SRN should take / avoid:** Mostly not applicable, since SRN is PQ from genesis. Keep it as the pattern for a future signature-scheme migration: commit to a hash of the new key well before it is needed.
- **Sources:** [8] (read via PMC full text, summarised by fetch tool; ePrint 2018/213 also exists)

#### 5. Cuckoo Cycle (Tromp), Cuckatoo/Cuckaroo, and Grin status
- **What it is:** A graph-theoretic PoW. Find a cycle of length L = 42 in a random bipartite graph whose edges come from a keyed hash. It is meant to be memory-latency-bound, a "proof of SRAM", with verification costing only 42 edge hashes.
- **Mechanism:**
  - **Edges.** Edge i = (u_{h_k(2i)} mod N/2, v_{h_k(2i+1)} mod N/2), with h = siphash, a 256-bit key K, 64-bit input and output, N ≤ 2^64 a power of two, and M = N/2 edges ([9] §3–4).
  - **Cycle odds.** In random bipartite graphs with average degree 1, "length L cycles occur with frequency approximately 1/L" ([9] Abstract). The default M/N = 1/2 "gives a solution probability of roughly 2.2%" ([9] §10).
  - **Difficulty.** Difficulty is controlled not by M but by an extra hashcash step: the SHA-256 digest of the sorted cycle nonces must be < T ([9] §10). The same structure appears in Andersen's description ([11] §2).
  - **Cycle length.** Cycle length should be at least 20, and Tromp suggests 42, the midpoint of "20-64" ([9] §13). The case L = 2 has a TMTO with "a slowdown of only 1.75 — a lack of memory-hardness".
  - **Cuckatoo (current README) [10]:**
    - The graph has N+N nodes and N edges, with N = 2^n and n from 10 up to 64, and a 42 "node-pair-cycle" is sought.
    - The lean miner uses 1 bit per edge plus 1 bit per node and is latency-bound.
    - The mean miner uses 33 bits per edge, is about 4× faster, and is bandwidth-bound.
    - Edge trimming removes over 99.9% of edges and dominates runtime.
    - "running in sub-linear time is out of the question" (classically).
    - Performance: one 2^29-edge attempt takes 10.5 s single-threaded (mean, 2,200 MB) on an i7-4790K, or 32.8 s with the lean solver at 128 MB.
- **Proves / assumes:**
  - Heuristic only: "Lacking rigorous proofs of memory hard-ness, Cuckoo Cycle should be considered a heuristic scheme" ([9] §2).
  - Tromp's claims, backed by bounties: siphash-2-4 is safe, and trading memory for time "incurs at least one order of magnitude extra slowdown" ([10]).
  - **On quantum, the README states: "Unlike Hashcash, Cuckoo Cycle is immune from quantum speedup by Grover's search algorithm."** ([10], line 19). The README and the paper give **no proof or analysis**. I found no paper that backs the claim (see §6).
- **Strongest known attack / failure:**
  - **Andersen (2014 draft):** found a solver using "an order of magnitude less memory than it was initially claimed to require" and "a near-linear time/memory tradeoff for the most computationally intensive part" ([11] Abstract). Edge trimming also came from Andersen ([9] §11).
  - **Linear TMTO bounty claimed (2025):** On April 11, 2025, Stephan Theisgen submitted a solver ("splean") that claims Tromp's $10,000 bounty. The bounty asks for "at most N/k bits while finding 42-cycles up to 10 k times slower", and Tromp paid it on April 30.
    - Tromp now says his "at least one order of magnitude" estimate "turned out to be overly pessimistic. It looks to be closer to half an order of magnitude".
    - He argues small-memory ASICs still lose on energy: they need about (k+1000) hashes per edge versus fewer than 6 for the lean miner ([10] "Linear Time-Memory Trade-Off Bounty").
  - **ASICs:** Tromp himself labels lean mining "ASIC Friendly": "cuckatoo33 requires 1 GB of SRAM", spread over multiple chips ([10]).
  - **Grin's two-algorithm history ([12] "Two Algorithms"):**
    - Cuckatoo32+ is "the primary algorithm, meant to be ASIC-friendly. Begins at 10% and evolves to 100% over 2 years."
    - Cuckaroo29 is "the secondary algorithm, aimed to be ASIC-resistant. Begins at 90% and decreases to 0% after 2 years", with "scheduled hardforks every 6 months, in which Cuckaroo29 is modified".
    - "Cuckatoo31+ was initially the primary PoW but was phased out completely after 18 months".
    - Grin chose to accept ASICs on the primary PoW rather than resist them.
  - Current Grin market or hashrate status: not checked beyond the docs and the README bounty log (an M1 Ultra C32 bounty was paid July 2, 2026, per [10]).
- **SRN should take / avoid:**
  - Take: Tromp's own framing. Cuckoo is a heuristic memory-bound PoW that becomes an SRAM-ASIC PoW; there are no hardness proofs. SRN should not market "ASIC resistance" or "quantum immunity".
  - Avoid without analysis: SRN swaps siphash-2-4 for AES-256-CTR keyed by SHAKE256(header). Tromp's bounties and smhasher arguments cover siphash only. AES-CTR is fine as a PRF, but its cost profile (AES-NI on CPUs, cheap AES cores on ASICs) changes the hash-to-memory balance Tromp tuned. Re-measure the lean and mean miner balance and the trimming cost.
  - Take: the post-2025 TMTO data, half an order of magnitude rather than ≥10×, as the realistic memory-hardness margin in SRN's threat model.
- **Sources:** [9] (read primary, paper v. April 2, 2019, sections cited), [10] (read primary: README, commit of 2026-08-26), [11] (read primary, Abstract and §2), [12] (read primary docs page via fetch tool)

#### 6. Does memory-hardness help against a quantum miner? (Cuckoo under Grover)
- **What it is:** The open question at the centre of SRN's PoW choice.
- **Mechanism (what is sourced):**
  - Blocki, Holman and Lee frame it for data-independent MHFs (iMHFs). A classical attacker must evaluate f at least m = |X| times, while "a quantum attacker running Grover's algorithm only requires O(√m) blackbox calls to a quantum circuit C_{G,H} evaluating the function". The cost of a quantum attack is therefore the space-time (width × depth) of C_{G,H}.
  - "A legal black pebbling strategy for the graph G does not necessarily imply the existence of a quantum circuit with comparable complexity". The reason is the No-Deletion theorem, so they introduce a parallel reversible pebbling game ([13] Abstract).
  - This covers Argon2i-A/B, DRSample and line graphs. It does not cover data-dependent puzzles such as Cuckoo.
  - Aggarwal's Momentum result is a concrete case where structure caps the quantum advantage at T → T^{2/3} instead of T → T^{1/2} ([5] §IV.A).
- **SRN analysis (unsourced; flag as reasoning):**
  - **Setup.** Let A be the expected number of graph attempts per block (≈ 2^256/(T·p_c), with p_c ≈ 1/42 or about 2.2%), and C(N) the cost of one solve.
    - A generic quantum miner runs Grover over nonces, with an oracle that coherently builds the graph, trims it and detects a 42-cycle, then checks the digest against T.
    - By BBBV and Zalka [2, 3], it needs Θ(√A) oracle calls, so the query speedup over classical (A calls) is √A. Memory-hardness does **not** remove this factor.
  - **What memory-hardness changes is the cost of each call:**
    - The oracle must hold about 2N bits of trimming state coherently, i.e. on the order of N logical qubits, or a QRAM of that size, because access patterns are data-dependent.
    - For N = 2^29 to 2^32 that is about 10^9 logical qubits. Grover on SHA-256 needs 2,402 ([5] §III.A).
    - The oracle depth is at least the classical solve time, divided by any parallelism.
  - **So the honest claim is:** the asymptotic query speedup is quadratic in the attempt count, and the concrete per-query quantum cost is enormous. Tromp's "immune" overstates this.
  - **Design lever 1:** keep A small relative to N. Push work into graph size, not into the hashcash target, because the Grover gain is √A.
  - **Design lever 2:** quantum share falls as 1/√D (§2). Both levers match the SRN brief's crux: the only levers are per-attempt quantum memory cost and the number of sequential quantum steps that fit in τ.
  - **Caveat:** moving work into N worsens progress-freeness and makes block-time variance per attempt coarser. Tromp's attempts take seconds ([10] Performance). Equally, Grover cannot run longer than τ without being overtaken (Sattath, §3).
- **Strongest known attack / failure:** No paper found that analyses a quantum algorithm for finding cycles in Cuckoo graphs. I also found no paper on quantum query complexity for finding a fixed-length cycle in a sparse random graph given by an edge-generating oracle, which could beat O(N) per attempt. **OPEN.**
- **SRN should take / avoid:**
  - Take: state the PoW claim as (√A query speedup) × (oracle needs about N logical qubits of coherent memory).
  - Take: commission or derive a reversible-circuit cost estimate for one Cuckatoo trimming round, as Aggarwal did for SHA-256.
  - Avoid: any "Grover-immune" wording.
- **Sources:** [13] (read abstract only), [5], [2], [3], [10]; search "Cuckoo Cycle proof-of-work quantum Grover speedup analysis memory-hard quantum" (extended web search), which returned only the README claim and classical TMTO work.

#### 7. Equihash (Biryukov & Khovratovich, NDSS 2016), the Zcash parameters, ASICs, and quantum k-xor
- **What it is:** An asymmetric memory-hard PoW based on the generalized birthday (k-XOR) problem, solved with Wagner's algorithm plus "algorithm binding" ([14] Abstract).
- **Mechanism:**
  - Find a 160-bit nonce V and 2^k values of (n/(k+1)+1) bits each such that the XOR of the hashes is 0, with algorithm-binding constraints on the indices ([14] §IV, Fig. 2).
  - Costs: memory M = 2^{n/(k+1)+k} bytes; time T = (k+1)·2^{n/(k+1)+d} hash calls; solution size 2^k(n/(k+1)+1)+160 bits; verification 2^k hashes ([14] §IV).
  - Reference point: "a reference implementation of a proof-of-work requiring 700 MB of RAM runs in 30 seconds on a 1.8 GHz CPU, increases the computations by the factor of 1000 if memory is halved, and presents a proof of just 120 bytes" ([14] Abstract).
  - Table I: (n, k) = (144, 5) needs 704 MB, 2^27.5 time, 2^106 memoryless time, and a 120 B solution.
  - **Zcash:** "The Equihash parameters for Mainnet and Testnet are n = 200, k = 9", with N = 2^{k+1}+1... sequence derived from header and nonce, i.e. 512-XOR ([15] §7.7.1 "Equihash", spec v2026.9.1).
- **Proves / assumes:** Security rests on the best known generalized-birthday algorithms and on tradeoff propositions (Props 3–7). It is not a lower bound. The paper contains no quantum analysis (grep of the full text for "quantum" and "Grover": no hits).
- **Strongest known attack / failure:**
  - **ASICs (secondary):** CoinDesk (May 3, 2018) reported that Bitmain's Antminer Z9 mini Equihash ASIC (10k Sol/s) was announced with June shipments. The later Antminer Z9 is listed at about 41–42 kSol/s in 2018 (CryptoSlate: 40.8k Sol/s ±5%; ASICMinerValue: 42 kH/s; power figures conflict, 970 W vs 1150 W) ([17], secondary, from search results; Bitmain primary not found).
  - **Quantum:** Grassi, Naya-Plasencia and Schrottenloher (ASIACRYPT 2018) show that with qRAM, "k-xor can be solved in time Õ(2^{n/(2+⌊log₂ k⌋)}) using Õ(2^{n/(2+⌊log₂ k⌋)}) qRAM (instead of O(2^{n/(1+⌊log₂ k⌋)}))". In the low-qubit setting, a quantum speedup or memory improvement over Wagner exists for k ≤ 7 ([16] slides 10, 19).
  - **SRN arithmetic (mine):** Zcash's 512-XOR with n = 200 goes from classical 2^{200/10} = 2^20 to quantum about 2^{200/11} ≈ 2^18.2 (with equal qRAM). That is only about a 3.5× gain, ignoring polylog factors and the qRAM cost. Generalized-birthday PoWs therefore get a much weaker than quadratic quantum speedup on the inner problem. Grover on the outer nonce or target search still applies.
- **SRN should take / avoid:**
  - Take: Equihash is the one memory-hard PoW with a published quantum algorithm analysis, and it shows the quantum gain on the inner birthday problem is tiny. This is the closest published evidence for "memory/structure limits quantum gain".
  - Avoid: assuming memory-hard means ASIC-resistant. Equihash got an ASIC about two years after the paper.
- **Sources:** [14] (read primary), [15] (read primary, §7.7.1), [16] (read slides; paper LNCS 11272 pp. 527–559 per search, not opened), [17] (secondary)

#### 8. RandomX (Monero; tevador)
- **What it is:** A CPU-optimised PoW using random code execution in a VM plus memory-hard techniques "to minimize the efficiency advantage of specialized hardware" ([18] README).
- **Mechanism:**
  - Fast mode needs 2080 MiB of shared memory. Light mode needs 256 MiB and is "significantly slower".
  - The dataset is RANDOMX_DATASET_BASE_SIZE 2,147,483,648 + EXTRA_SIZE 33,554,368 bytes; the cache is 262,144 one-KiB Argon2 blocks ([18] specs.md table).
  - The dataset size was chosen under a verification-time constraint ("Ideally... at least 4 GiB"). The light/fast performance ratio is 8, and SuperscalarHash makes light-mode mining inefficient ([18] design.md §1.4).
  - "To achieve ASIC resistance, the key K must change and must not be miner-selectable" ([18] README).
- **Proves / assumes:** No hardness proof. The aim is ASIC resistance; the design doc does not mention quantum resistance (grep: no "quantum" hits).
- **Strongest known attack / failure:** The audits found nothing critical. "Between May and August 2019, RandomX was audited by 4 independent security research teams": Trail of Bits (28,000 USD), X41 D-SEC (42,000 EUR), Kudelski Security (18,250 CHF) and QuarksLab (52,800 USD). "None of the audits found any critical vulnerabilities, but several changes in the algorithm and the code were made" ([18] README "Audits").
- **SRN should take / avoid:**
  - Take: the audit model (four independent audits before launch) and the explicit light/fast verification design if SRN's Cuckoo verification is ever not trivial.
  - Avoid: RandomX itself. Its large VM spec conflicts with SRN's small-codebase goal, and Grover on its outer target applies just as it does to hashcash.
- **Sources:** [18] (read primary: README, design.md, specs.md)

#### 9. Primecoin (Sunny King, July 7, 2013)
- **What it is:** The first non-hashcash PoW in a live coin. The work is finding prime chains: Cunningham chains of the first and second kind, and bi-twin chains ([19] Abstract).
- **Mechanism:**
  - The chain's origin must be divisible by the block header hash, and the quotient is the PoW certificate ("Non-Reusability of Proof-of-Work").
  - Primality is checked with a base-2 Fermat test, and difficulty is a chain length with a fractional part derived from the Fermat remainder ([19] §"Difficulty Adjustability").
- **Proves / assumes:** No proofs. The paper claims "additional potential scientific value" ([19] Conclusion).
- **Strongest known attack / failure:** Ofelimos says Primecoin's Cunningham primes are "mathematical objects of dubious usefulness". It also says generic useful work lets an attacker steer toward instances "easy for them (e.g., due to precomputation...)" ([22] §1).
- **SRN should take / avoid:** Avoid. Primecoin is the standard example that "useful" and secure pull in opposite directions.
- **Sources:** [19] (read primary), [22]

#### 10. Useful work: Ball–Rosen–Sabin–Vasudevan; Ofelimos; Permacoin; why useful work is hard (Bonneau et al. SoK)
- **What it is:** Attempts to make PoW computations valuable beyond consensus.
- **Mechanism:**
  - **Ball et al., "Proofs of Useful Work" (ePrint 2017/203):** PoWs based on delegating the evaluation of low-degree polynomials from average-case fine-grained complexity (Orthogonal Vectors, 3SUM, APSP). The ePrint page now notes that reviewers found the paper's PoUW definition "is already satisfied by a generic naive construction" and points to 2018/559 ([20]).
  - **The CRYPTO 2018 version** is "Proofs of Work from Worst-Case Assumptions" (ePrint 2018/559). It focuses on non-amortizability via a direct-sum theorem, and its abstract does not claim usefulness ([21]). Ofelimos states that "the published version of the work retracted the 'usefulness' dimension", and that the construction "does not introduce any variance in puzzle-completion time", so it is unsuited to permissionless ledgers ([22] §1.2).
  - **Ofelimos (CRYPTO 2022, LNCS 13508, pp. 339–369):**
    - Users post problem instances and lock funds. Miners run Doubly Parallel Local Search (DPLS), framed as a "moderately hard" DAG computation, with pre-hashing, useful-work computation, post-hashing and a SNARG.
    - It is proved secure "under a standard 'honest majority' assumption ... where the distance above 1/2 depends ... on 'moderate hardness advantage' ε". With no moderate-hardness guarantee at all (ε = 1), "our protocol remains secure with a bound close to 3/4" ([22] §1.1).
    - It "cannot resort to an idealized model (such as the Random Oracle Model)" for the useful part, and must bound the adversary's ability to "grind" ([22] §1.1).
  - **Permacoin (IEEE S&P 2014):** a scratch-off puzzle based on proofs of retrievability, so that mining "requires local, random access to a copy of a file". Non-outsourceability is enforced by tying puzzle solving to the miner's signing key, via a "floating-preimage signature scheme" ([24] Abstract, §4.3).
- **Proves / assumes, and why useful work is hard (sourced):**
  - **Bonneau et al. SoK §VI.B:** "A challenge for useful puzzles is that they must be automatically generated and verified with no trusted parties, otherwise this party could choose puzzles on which they already had a head start". Kroll et al. "argue that any useful puzzle must produce a pure public good, or else it might increase the amount mining by the amount it recovers". Puzzles must also be "progress-free" (scratch-off) for fairness ([23] §VI.B).
  - **Permacoin's introduction:** useful tasks such as protein folding lack "the predictable solution times and efficient public verifiability required for Bitcoin" ([24] §1).
  - **Ofelimos §1:** generic work lets "an attacker ... direct the system towards solving problem instances that are easy for them (e.g., due to precomputation or other private advantages 'hidden' in the underlying instance-space structure)". It also notes that miners' wins are no longer independent Poisson processes ([22] §1).
- **Strongest known attack / failure:** Ofelimos lists earlier PoUW proposals where "concrete attacks by e.g., an adversary who directly plants easy instances to solve, are feasible" ([22] §1.2).
- **SRN should take / avoid:**
  - Avoid making relay or agent work the consensus PoW. Relay traffic is exactly an "adversary-chosen instance" that a node can manufacture: SRN's crux, Bonneau's "head start" problem, and Ofelimos' "planted easy instances".
  - Take: if SRN ever wants useful PoW, Ofelimos is the only one with a ledger-security proof, and it needs SNARGs plus an honest majority with a ε-dependent margin.
- **Sources:** [20], [21] (read abstract pages only), [22] (read primary, §1–1.2), [23] (read primary, §VI.B), [24] (read primary, abstract and §1, §4.3)

#### 11. Selfish mining: Eyal & Sirer (FC 2014); Sapirshtein, Sompolinsky, Zohar (FC 2016)
- **What it is:** Withholding blocks lets a miner earn more than its share of hash power α. Here γ is the fraction of honest miners who mine on the attacker's block during a tie.
- **Mechanism and exact statements:**
  - **Eyal & Sirer, Observation 1:** "For a given γ, a pool of size α obtains a revenue larger than its relative size for α in the following range: (1−γ)/(3−2γ) < α < 1/2" (eq. 9).
    - γ = 0 gives a threshold of 1/3. γ = 1/2 gives 1/4. With γ = 1, "the threshold is therefore zero, and a pool of any size can benefit" ([25] §4.4).
    - Their fix: when a node sees two equal-length branches, it propagates both and mines on one chosen uniformly at random, giving γ = 1/2 and threshold 1/4 ([25] §6.2, Abstract: "protects against selfish mining pools that command less than 1/4 of the resources").
    - They also argue that "the current Bitcoin protocol has γ → 1, and therefore a threshold of almost zero" ([25] §6).
  - **Sapirshtein et al.:**
    - They solve selfish mining as an MDP for ε-optimal policies. Optimal policies beat SM1 and lower the profit threshold ([26] Abstract).
    - At γ = 0 the optimal threshold is only slightly below 1/3. Fig. 2 plots it with a y-axis from 0.300 to 0.335, and the text gives no exact value. Table 2 (γ = 0): α = 1/3 earns 0.33705 under ε-OPT against 1/3 under SM1.
    - **0.2321 belongs to Eyal–Sirer's uniform tie-breaking fix (γ = 0.5), not to γ = 0:** "attackers in the range {γ = 0.5, 0.2321 < α < 0.5} benefit from this modification. In particular, the profit threshold deteriorates from 0.25 to 0.2321" ([26] §5.4).
    - With propagation delays, "the profit threshold vanishes" (Claim 7: a strictly better-than-honest response exists "for any α > 0") ([26] §1 item 4, §6).
    - Any attacker for which selfish mining is profitable can double-spend at no cost ([26] §1 item 5).
- **Proves / assumes:** A Markov model with zero propagation delay, except Sapirshtein §6. Rewards come per block only; difficulty adjustment is ignored.
- **SRN should take / avoid:**
  - Take: assume the honest-majority bound A2 (> 1/2) is not the real safety margin. Use about 1/4 to 1/3 with γ-mitigating fork choice, and the threshold falls toward 0 with delays.
  - Combine with Sattath's quantum fork correlation (§3).
  - SRN's EIP-1559 burn and tail emission change the reward model, so redo the MDP for SRN's reward schedule.
- **Sources:** [25] (read primary, arXiv v5), [26] (read primary, arXiv v2)

#### 12. Double-spend probability: Nakamoto §11; Rosenfeld; Grunspan & Pérez-Marco
- **What it is:** The probability that an attacker with hash share q reverses a payment after z (or n) confirmations.
- **Mechanism and exact values:**
  - **Nakamoto §11:** a Poisson model with λ = z·q/p for attacker progress and catch-up probability (q/p)^{z−k}.
    - q = 0.1: z = 5 gives P = 0.0009137; z = 6 gives P = 0.0002428.
    - Table "Solving for P less than 0.1%": q = 0.10 → z = 5; 0.15 → 8; 0.20 → 11; 0.25 → 15; 0.30 → 24; 0.35 → 41; 0.40 → 89; 0.45 → 340 ([27] §11).
  - **Rosenfeld (2012/2014):**
    - Models the attacker's blocks as negative binomial, P(m) = C(m+n−1, m)·p^n·q^m, with one block pre-mined.
    - Success probability r = 1 − Σ_{m=0}^{n} C(m+n−1, m)(p^n q^m − p^m q^n) if q < p, and 1 otherwise (eq. 1) ([28] §4).
    - At q = 10%, 2, 4 and 6 confirmations keep success below 10%, 1% and 0.1% respectively ([28] §5).
    - Table 1 values: q = 10%, n = 6 → 0.059%; q = 20%, n = 6 → 2.331%; q = 30%, n = 6 → 15.645%; q = 40%, n = 6 → 49.300%; q = 30%, n = 10 → 6.511%.
    - "There is nothing special about the default, often-cited figure of 6 confirmations" ([28] §5).
    - Rosenfeld's model differs from Nakamoto's (pre-mined block, negative binomial), so the two tables are not directly comparable.
  - **Grunspan & Pérez-Marco:**
    - Closed form P(z) = I_{4pq}(z, 1/2), the regularized incomplete beta function (Theorem 1 / 6.1).
    - Asymptotically P(z) ~ s^z/√(π(1−s)z) with s = 4pq (Theorem 2).
    - Confirmations needed for P < 0.1%: q = 0.10 → 6; 0.15 → 9; 0.20 → 13; 0.25 → 20; 0.30 → 32; 0.35 → 58; 0.40 → 133; 0.45 → 539.
    - Their "z_SN" (Nakamoto) row lists q = 0.40 → 81, while Nakamoto's own table says 89. The other entries match ([29] Table 1/4 vs [27] §11).
- **Proves / assumes:** All three assume a fixed hash share and independent Poisson block arrivals, with no network delay. Quantum Grover miners break the Poisson assumption ([6]).
- **SRN should take / avoid:**
  - Take: use the Grunspan–Pérez-Marco closed form, or Rosenfeld's eq. 1, for SRN's confirmation guidance, not Nakamoto's table, which underestimates risk.
  - Take: SRN payment-channel opens, claims and refunds with expiry need a confirmation depth z chosen from these tables at SRN's assumed q. With block time τ shorter than Bitcoin's, confirmations scale in blocks, not minutes.
- **Sources:** [27] (read primary, §11), [28] (read primary, §4–5, Table 1), [29] (read primary, Theorems 1–2, Table 1)

---

### Sources (global list)
1. L. K. Grover, "A fast quantum mechanical algorithm for database search", STOC '96 (venue per brief; arXiv quant-ph/9605043 read), Summary/§1, https://arxiv.org/abs/quant-ph/9605043, accessed 2026-12-06. Verified: read primary (arXiv). STOC page numbers not verified.
2. C. H. Bennett, E. Bernstein, G. Brassard, U. Vazirani, "Strengths and Weaknesses of Quantum Computing", SIAM J. Comput. (special issue on quantum computing; the PDF header says "To appear"), 1997, Abstract and §1, https://arxiv.org/abs/quant-ph/9701001, accessed 2026-12-06. Verified: read primary (arXiv). Volume/pages not verified.
3. C. Zalka, "Grover's quantum searching algorithm is optimal", arXiv quant-ph/9711070v2 (1999), Abstract, §1, §4 eq. (23)–(26), https://arxiv.org/abs/quant-ph/9711070, accessed 2026-12-06. Verified: read primary. Journal version (Phys. Rev. A) not verified.
4. R. M. Gingrich, C. P. Williams, N. J. Cerf, "Generalized quantum search with parallelism", Phys. Rev. A 61(5):052313 (2000). Secondary: reference [GWC00] in [5]; not opened.
5. D. Aggarwal, G. K. Brennen, T. Lee, M. Santha, M. Tomamichel, "Quantum attacks on Bitcoin, and how to protect against them", Ledger vol. 3 (2018), DOI 10.5195/ledger.2018.127; arXiv:1710.10377v1, Abstract, §III.A, §III.B, §III.C, §IV.A, §IV.B, Tables II–III, Figs. 1–4, Appendix A, https://arxiv.org/abs/1710.10377 and https://ledgerjournal.org/ojs/ledger/article/view/127, accessed 2026-12-06. Verified: read primary (arXiv full text; Ledger landing page for volume and DOI). Page range not listed on the Ledger page.
6. O. Sattath, "On the insecurity of quantum Bitcoin mining", arXiv:1804.08118v4 (Feb 2019), Abstract, Intro, Algorithm 1, Fig. 1, Open Problem 1, countermeasure section, https://arxiv.org/abs/1804.08118, accessed 2026-12-06. Verified: read primary. Journal version not verified.
7. T. Lee, M. Ray, M. Santha, "Strategies for Quantum Races", ITCS 2019, LIPIcs vol. 124, pp. 51:1–51:21; arXiv:1809.03671. Secondary: reference entry and summary in [6]; not opened.
8. I. Stewart, D. Ilie, A. Zamyatin, S. Werner, M. F. Torshizi, W. J. Knottenbelt, "Committing to quantum resistance: a slow defence for Bitcoin against a fast quantum computing attack", Royal Society Open Science 5(6):180410, 2018, https://pmc.ncbi.nlm.nih.gov/articles/PMC6030263 (also ePrint 2018/213), accessed 2026-12-06. Verified: read via fetch tool (full-text summary and quotes).
9. J. Tromp, "Cuckoo Cycle: a memory bound graph-theoretic proof-of-work" (paper version dated April 2, 2019; FC 2015 Bitcoin workshop, Springer chapter DOI 10.1007/978-3-662-48051-9_4 per search result), Abstract, §1–4, §10–13, §17, https://github.com/tromp/cuckoo/blob/master/doc/cuckoo.pdf, accessed 2026-12-06. Verified: read primary.
10. J. Tromp, tromp/cuckoo README.md (last commit touching README: 2026-08-26), sections: intro (line 19 Grover claim), "Lean mining", "Mean mining", "ASIC Friendly", "Cycle finding", "Performance", "Linear Time-Memory Trade-Off Bounty", "Apple M1 Cuckatoo32 Ultra Bounty", https://github.com/tromp/cuckoo, accessed 2026-12-06. Verified: read primary.
11. D. G. Andersen, "Exploiting Time-Memory Tradeoffs in Cuckoo Cycle", preliminary working draft, 1 Aug 2014, Abstract, §2, http://www.cs.cmu.edu/~dga/crypto/cuckoo/analysis.pdf, accessed 2026-12-06. Verified: read primary (abstract and §2–4 opening).
12. Grin documentation, "Proof of Work", sections intro and "Two Algorithms", https://docs.grin.mw/about-grin/proof-of-work/, accessed 2026-12-06. Verified: read primary via fetch tool.
13. J. Blocki, B. Holman, S. Lee, "The Parallel Reversible Pebbling Game: Analyzing the Post-Quantum Security of iMHFs", arXiv:2110.04191 (TCC 2022 per search result), Abstract, https://arxiv.org/abs/2110.04191, accessed 2026-12-06. Verified: read abstract only.
14. A. Biryukov, D. Khovratovich, "Equihash: Asymmetric Proof-of-Work Based on the Generalized Birthday Problem", NDSS 2016, Abstract, §II, §IV, Table I, https://www.ndss-symposium.org/wp-content/uploads/2017/09/equihash-asymmetric-proof-of-work-based-generalized-birthday-problem.pdf, accessed 2026-12-06. Verified: read primary.
15. D. Hopwood et al., "Zcash Protocol Specification", version v2026.9.1-75-g7ce1d6 [NU7], dated December 5, 2026, §7.7.1 "Equihash", https://zips.z.cash/protocol/protocol.pdf, accessed 2026-12-06. Verified: read primary.
16. L. Grassi, M. Naya-Plasencia, A. Schrottenloher, "Quantum Algorithms for the k-xor Problem", ASIACRYPT 2018 (LNCS 11272, pp. 527–559 per search result; not opened). Slides "kxor-slides-v3", Dec 3, 2018, slides 10 and 19, https://asiacrypt.iacr.org/2018/files/SLIDES/MONDAY/421/1610-1700/kxor-slides-v3.pdf, accessed 2026-12-06. Verified: read primary slides; paper text not opened (core.ac.uk returned 403; HAL link was dead).
17. Secondary: CoinDesk, "Bitmain's latest crypto ASIC can mine Zcash", May 3, 2018 (https://www.coindesk.com/markets/2018/05/03/bitmains-latest-crypto-asic-can-mine-zcash); CryptoSlate product page "Antminer Z9" (https://cryptoslate.com/products/antminer-z9/); ASICMinerValue "Antminer Z9" (https://www.asicminervalue.com/miners/bitmain/antminer-z9); accessed 2026-12-06. Verified: secondary, from search-result summaries only; pages not opened.
18. tevador et al., RandomX README.md ("Audits" section, mode sizes), doc/design.md §1.3–1.4, §3.4, doc/specs.md parameter table, https://github.com/tevador/RandomX, accessed 2026-12-06. Verified: read primary.
19. S. King, "Primecoin: Cryptocurrency with Prime Number Proof-of-Work", July 7, 2013, Abstract, "Non-Reusability of Proof-of-Work", "Difficulty Adjustability", Conclusion; copy at https://raw.githubusercontent.com/papers-we-love/papers-we-love/main/digital_currency/primecoin.pdf, accessed 2026-12-06. Verified: read primary (mirror copy).
20. M. Ball, A. Rosen, M. Sabin, P. N. Vasudevan, "Proofs of Useful Work", IACR ePrint 2017/203 (abstract page, including the revision note), https://eprint.iacr.org/2017/203, accessed 2026-12-06. Verified: read abstract page only (via fetch tool).
21. M. Ball, A. Rosen, M. Sabin, P. N. Vasudevan, "Proofs of Work from Worst-Case Assumptions", CRYPTO 2018; IACR ePrint 2018/559, https://eprint.iacr.org/2018/559, accessed 2026-12-06. Verified: read abstract page only (via fetch tool).
22. M. Fitzi, A. Kiayias, G. Panagiotakos, A. Russell, "Ofelimos: Combinatorial Optimization via Proof-of-Useful-Work. A Provably Secure Blockchain Protocol", CRYPTO 2022, LNCS 13508, pp. 339–369, DOI 10.1007/978-3-031-15979-4_12, §1, §1.1, §1.2, https://crypto.iacr.org/2022/papers/538804_1_En_12_Chapter_OnlinePDF.pdf (ePrint 2021/1379), accessed 2026-12-06. Verified: read primary (§1–1.2; Theorem statements in §6 not read).
23. J. Bonneau, A. Miller, J. Clark, A. Narayanan, J. A. Kroll, E. W. Felten, "SoK: Research Perspectives and Challenges for Bitcoin and Cryptocurrencies", IEEE S&P 2015, §VI.B "Alternative computational puzzles", https://www.jbonneau.com/doc/BMCNKF15-IEEESP-bitcoin.pdf, accessed 2026-12-06. Verified: read primary.
24. A. Miller, A. Juels, E. Shi, B. Parno, J. Katz, "Permacoin: Repurposing Bitcoin Work for Data Preservation", IEEE S&P 2014 (pp. 475–490 per secondary catalog record), Abstract, §1, §4.3, https://www.andrew.cmu.edu/user/bparno/papers/permacoin.pdf, accessed 2026-12-06. Verified: read primary (abstract, §1, §4.3 heading area).
25. I. Eyal, E. G. Sirer, "Majority is not Enough: Bitcoin Mining is Vulnerable", FC 2014; arXiv:1311.0243v5, Abstract, §4.4 Observation 1 / eq. (9), §6, https://arxiv.org/abs/1311.0243, accessed 2026-12-06. Verified: read primary.
26. A. Sapirshtein, Y. Sompolinsky, A. Zohar, "Optimal Selfish Mining Strategies in Bitcoin", FC 2016; arXiv:1507.06183v2, Abstract, §1, Fig. 2, Table 2, §5.4, §6 Claim 7, https://arxiv.org/abs/1507.06183, accessed 2026-12-06. Verified: read primary.
27. S. Nakamoto, "Bitcoin: A Peer-to-Peer Electronic Cash System", 2008, §11 "Calculations", https://bitcoin.org/bitcoin.pdf, accessed 2026-12-06. Verified: read primary.
28. M. Rosenfeld, "Analysis of hashrate-based double-spending", Dec 11, 2012 (latest version Feb 12, 2014), arXiv:1402.2009v1, §4 eq. (1), §5, Table 1, https://arxiv.org/abs/1402.2009, accessed 2026-12-06. Verified: read primary.
29. C. Grunspan, R. Pérez-Marco, "Double spend races", arXiv:1702.02867v3 (May 2020), Theorems 1, 2 and 6.1, Tables 1 and 4, https://arxiv.org/abs/1702.02867, accessed 2026-12-06. Verified: read primary.

### Not found / unverified
- **Exact venue page numbers** for Grover (STOC '96), BBBV (SIAM J. Comput. 26(5)?), Zalka (Phys. Rev. A?), Eyal–Sirer (FC 2014 LNCS), Sapirshtein (FC 2016 LNCS) and Sattath (journal version, which I believe is Int. J. Inf. Secur. 2020): UNVERIFIED. The DBLP API returned non-JSON (blocked), so I cite the arXiv versions I read.
- **Quantum analysis of Cuckoo Cycle / cycle-finding:** none found. I ran an extended web search, read Tromp's README and paper, and read Andersen. Tromp's README line "immune from quantum speedup by Grover's search algorithm" has no supporting analysis. **OPEN.**
- **Quantum query complexity of finding a fixed-length (42) cycle in a sparse random graph given by an edge oracle:** not searched to completion, so not found. **OPEN.**
- **Whether memory-hardness helps against quantum:** the only sourced material is Blocki–Holman–Lee (iMHFs, reversible pebbling; abstract only), Aggarwal's Momentum bound (T^{2/3}), and GNS k-xor (small gain for large k). No source covers data-dependent MHFs or Cuckoo. **OPEN.**
- **Ball et al. 2017 "what useful means":** only the abstract pages were read (eprint.iacr.org PDFs are behind a Cloudflare challenge). Their §1 argument on why useful work is hard was not read. I used Bonneau §VI.B and Ofelimos §1 instead.
- **Bitmain Z9:** no Bitmain primary source found. The specs are secondary and conflict on power (970 W vs 1150 W).
- **GNS k-xor full paper:** results taken from the authors' ASIACRYPT slides; the paper PDF was not opened.
- **"Bard, Kapron" quantum mining paper:** not searched, not found; do not cite.
- **Sapirshtein γ = 0 optimal threshold exact value:** the paper gives it only graphically (Fig. 2, slightly below 1/3). The often-quoted 0.2321 applies to γ = 0.5 with uniform tie-breaking.
- **Grunspan's z_SN row** says 81 at q = 0.40, while Nakamoto's table says 89: a transcription discrepancy in [29]. Use Nakamoto's own table for Nakamoto's numbers.
- **Grin network status in 2026** (hashrate, any further PoW changes): not checked beyond the docs and README bounty log.
- **RandomX Monero activation date:** not checked (not requested).

### Top claims for SRN
1. Grover is exactly optimal for black-box search (BBBV o(2^{n/2}) lower bound; Zalka exact optimality), and S parallel quantum machines gain only √S. So a quantum miner's effective rate scales as √(machines) and as √D, and a quantum miner's network share falls as 1/√D [2][3][5].
2. Aggarwal et al. (model-based, 2017): one quantum computer at 66.7 MHz manages about 13.8 GH/s effective against a 14 TH/s ASIC, using 2,402 logical and 4.4×10⁶ physical qubits. No Grover-capable machine exists before about 2028 even in their optimistic case, but ECDSA could fall in under 10 minutes "as early as 2027". SRN's PQ signatures close the bigger hole [5].
3. "Cuckoo Cycle is immune from Grover" is the designer's unsupported README claim. The defensible statement is a √A query speedup over A graph attempts, where each quantum query must coherently hold about N bits of graph state (≈10⁹ logical qubits at N = 2^29–2^32, against 2,402 for SHA-256). No paper analyses this, so it is OPEN, and SRN should minimise A by putting work into N [10][13][5].
4. Memory-hard does not mean ASIC-resistant, and Cuckoo's memory-hardness margin is smaller than claimed. Tromp's linear-TMTO bounty was paid in April 2025, with the slowdown now "closer to half an order of magnitude". Grin made its primary PoW explicitly ASIC-friendly (Cuckatoo32+), and Equihash got Bitmain ASICs in 2018 [10][12][17].
5. Quantum Grover mining breaks Poisson/progress-free block arrival. Sattath models stale rates of ≈5% at t = 1 min and 50% at t ≈ 7.96 min, and proposes timestamp-aware tie-breaking. SRN's fork-choice and confirmation-depth math (use Grunspan–Pérez-Marco P(z) = I_{4pq}(z, 1/2), not Nakamoto's table) needs a quantum term [6][29].
6. The selfish-mining threshold is 1/3 at γ = 0, 1/4 with uniform tie-breaking (0.2321 under optimal strategies), and 0 with γ = 1 or with propagation delay. SRN's A2 "> 1/2" is not the operative bound [25][26].

---

## 6. Monetary policy: fee burn, tail emission, burn-and-mint, usage-linked issuance (item 6)

All access dates 2026-12-06. Where I computed a number myself from source data, it says "derived".

#### EIP-1559 base fee and burn (PRIORITY)
- **What it is:** Ethereum's fee mechanism. Each block has a protocol-set base fee per gas that every included transaction pays and that is burned. Users add a priority fee (tip) that goes to the block producer. Status "Final". Authors: Vitalik Buterin, Eric Conner, Rick Dudley, Matthew Slipper, Ian Norden, Abdelhamid Bakhta; created 2019-04-13 [1].
- **Mechanism (exact, from the spec's reference code [1], `validate_block`):**
  - Constants: `BASE_FEE_MAX_CHANGE_DENOMINATOR = 8`, `ELASTICITY_MULTIPLIER = 2`, `INITIAL_BASE_FEE = 1000000000` (1 gwei). The spec leaves the fork block as `INITIAL_FORK_BLOCK_NUMBER = 10 # TBD`.
  - Gas target: `parent_gas_target = parent.gas_limit // ELASTICITY_MULTIPLIER`. Blocks may use up to the gas limit, which is 2x the target.
  - If `parent_gas_used == parent_gas_target`: base fee unchanged.
  - If above target: `delta = max(parent_base_fee * (parent_gas_used - parent_gas_target) // parent_gas_target // 8, 1)`, and `base_fee = parent_base_fee + delta`.
  - If below target: `delta = parent_base_fee * (parent_gas_target - parent_gas_used) // parent_gas_target // 8`, and `base_fee = parent_base_fee - delta`.
  - So the base fee moves at most ±12.5% per block: +12.5% for a full (2x target) block, −12.5% for an empty one.
  - Priority fee: `priority_fee_per_gas = min(max_priority_fee_per_gas, max_fee_per_gas - base_fee_per_gas)`. The user pays `priority_fee + base_fee` per gas, and the miner receives `gas_used * priority_fee_per_gas`. Code comment: "miner only receives the priority fee; note that the base fee is not given to anyone (it is burned)". Spec text: "The base fee is always burned (i.e. it is destroyed by the protocol)." [1]
  - Activation: London hard fork, block 12,965,000, Aug 5, 2021, 12:33:42 PM UTC [2].
- **Proves / assumes:** The spec itself has no proofs. Its Security Considerations section expects miners might mine empty blocks to push the base fee down, and argues that this would take a cartel. Because "any miner can anonymously defect from a cartel", the attack is said to need about 50% or more of hashpower. The proposed fix is raising the elasticity multiplier [1]. For the formal analysis, see the Roughgarden item below.
- **Strongest known attack / failure:** (a) The base fee dynamics can oscillate. Leonardos et al. show that larger update step sizes give instability and formally chaotic behavior (Li-Yorke) [4]. (b) Variable-size blocks allow an expensive attack of chaining maximum-size blocks (Roughgarden takeaway 10, §8.6.5–8.6.6) [3]. (c) A finite block makes a "dream" mechanism impossible (Chung & Shi, below) [5].
- **SRN should take / avoid:**
  - Take the exact integer update rule (denominator 8, elasticity 2). It is simple and battle-tested. Its convergence is only proven for small step sizes [4], so do not raise the step size without analysis.
  - Burn the whole base fee. Partial burns are economically weaker (see Roughgarden Remark 8.2 below).

#### Roughgarden, "Transaction Fee Mechanism Design for the Ethereum Blockchain: An Economic Analysis of EIP-1559" (PRIORITY)
- **What it is:** A 58-page report funded by the Decentralization Foundation. arXiv:2012.00854v1, 1 Dec 2020 [3].
- **Mechanism:** It models a TFM as an allocation rule, a payment rule and a burning rule (Defs 5.1–5.11), then checks three guarantees at the time scale of one block:
  - MMIC (Def 5.14): myopic miners follow the rule.
  - UIC (Def 5.21): users have an obvious optimal bid, defined as a symmetric ex-post Nash equilibrium.
  - OCA-proofness (Def 5.26): no off-chain agreement between a miner and users beats the on-chain outcome in joint utility.
- **Proves / assumes:**
  - Thm 6.4: the 1559 mechanism is MMIC.
  - Cor 6.5: it is "(r + µ)-costly". Each unit of gas of fake transactions costs the miner the base fee r plus the marginal cost µ.
  - Remark 6.6 (role of the burn): "If the base fee was paid to miners rather than burned, the 1559 mechanism would only be µ-costly and fake transactions would be only mildly disincentivized." But "the primary motivation for the fee burn ... is to rule out its evasion by off-chain agreements."
  - Thm 6.8: it is UIC when the base fee is "not excessively low". Excessively low means demand at price r + µ exceeds the maximum block size, which happens in sudden demand spikes. The optimal bid is b*(v) = min{r + µ, v}.
  - Thm 6.12: it is OCA-proof.
  - Prop 8.1: if the base fee goes to the miner (the "1559-R" mechanism), the result is equivalent to a first-price auction. "A base fee provides UX improvements only if it is burned (or otherwise withheld from the miner)."
  - Remark 8.2: "burning an α fraction of the base fee is economically equivalent to having a fully burned base fee that is α times as large."
  - Remark 8.3: under 1559-R, miners can hold the base fee at the monopoly price by padding blocks with fake transactions at no cost.
  - Prop 8.4: fee-burning first-price auctions are not OCA-proof.
  - Key assumptions: myopic miners and single-block analysis (§§5–6). Longer-horizon collusion is handled only informally, as "detectable, game-theoretically fragile, or both" (§7.5).
  - Caveats (§7.6): miners may see the burn as taking their revenue, and 6 of 9 miners surveyed said they "would not implement it under any circumstances". The burn could also normalize some collusion, such as coordinating to avoid the base fee. Footnote 45: the burn lowers miner revenue, so the block reward alone must keep enough hashrate for security [3].
- **Strongest known attack / failure:**
  - Off-chain agreements defeat any design where the base fee is not burned (Prop 8.1, Remark 8.2).
  - Sustained cartel manipulation of the base fee is argued, not proven, to be fragile (§7.5).
  - Chung & Shi [5] later showed that with a finite block no non-trivial TFM is both UIC and 1-SCP. Roughgarden's "posted price, burn all" guarantees need an infinite block.
- **SRN should take / avoid:**
  - Corollary 6.5 and Remark 6.6 are the closest formal precedent for SRN's relay rule, but this mapping is my analogy, not a result from the paper. Self-dealing a payment of X costs about (b − α)·X plus real cost, where b is the burn rate and α the issuance rate. That is the same "γ-costly" idea, with γ equal to the net burn. Set α < b strictly.
  - Remark 8.2 warns that any value returned to the party that controls inclusion can be recaptured by side deals. SRN's α·X issuance to the relay is exactly such a return. Model α·X as a rebate that cuts the effective burn from b to b − α. Do not treat b alone as the deterrent.
  - Footnote 45: once fees are burned, the block reward (SRN's tail) must fund PoW security by itself.

#### Chung & Shi, "Foundations of Transaction Fee Mechanism Design" (SODA 2023)
- **What it is:** An impossibility and possibility paper on TFMs. arXiv:2111.03151 v1 was posted 4 Nov 2021; v3 on 4 Nov 2022. Journal reference: SODA 2023 [5].
- **Mechanism / results:**
  - Thm 1.1 (informal, quoted): "Suppose that the block size is finite. There does not exist a non-trivial, single-parameter transaction fee mechanism (TFM) that simultaneously satisfies UIC and 1-SCP. Moreover, this impossibility holds for both deterministic and randomized mechanisms." The only TFM with both properties confirms nothing and pays the miner nothing.
  - Thm 1.4: even with infinite block size, any (randomized) TFM that is UIC and 1-SCP "must always pay the miner nothing". Without a burn, users must also always pay nothing.
  - Thm 1.2: a randomized "burning second-price auction" achieves UIC, MIC and c-SCP under a relaxed "γ-strict utility" notion.
- **Proves / assumes:** These are single-shot auction models, and 1-SCP covers a side contract between the miner and one user.
- **Strongest known attack / failure:** Not applicable (theory).
- **SRN should take / avoid:**
  - Thm 1.4 is the formal version of SRN's crux, by analogy (my mapping). Any mechanism that pays the inclusion-controlling party (here, relays paid α·X) from what users pay is open to side contracts. Under these definitions, the only fully side-contract-proof way to pay relays is from a source independent of the transactions.
  - So treat α·X as a bounded, accepted leak, not a property the system guarantees.

#### Leonardos, Monnot, Reijsbergen, Skoulakis, Piliouras, "Dynamical Analysis of the EIP-1559 Ethereum Fee Market"
- **What it is:** A dynamical-systems analysis of the base fee update rule. arXiv:2102.10567 [4].
- **Mechanism / results (from the abstract, read):** The paper gives step-size bounds that suffice for global convergence (Lyapunov). "For larger step-sizes instability and even formally chaotic behavior are possible under a wide range of settings." It also bounds the range of base fees and includes experiments. I did not read the theorem thresholds.
- **Venue:** AFT 2021 (3rd ACM Conference on Advances in Financial Technologies). Secondary: from search result snippets; the arXiv comments field was empty.
- **SRN should take / avoid:** Keep the update step at or below EIP-1559's. Expect short-term block-size oscillation even in equilibrium.

#### Monero tail emission (PRIORITY)
- **What it is:** Monero's permanent, constant-absolute block reward floor after the main emission curve ends [6][7][8].
- **Mechanism:**
  - In `src/cryptonote_config.h` [6]:
    - `#define FINAL_SUBSIDY_PER_MINUTE ((uint64_t)300000000000) // 3 * pow(10, 11)`
    - `COIN = 10^12`
    - `DIFFICULTY_TARGET_V2 = 120` seconds
    - `MONEY_SUPPLY = (uint64_t)(-1)`
    - `EMISSION_SPEED_FACTOR_PER_MINUTE = 20`
  - In `get_block_reward` (`src/cryptonote_basic/cryptonote_basic_impl.cpp`) [6]:
    - `base_reward = (MONEY_SUPPLY - already_generated_coins) >> emission_speed_factor`
    - `if (base_reward < FINAL_SUBSIDY_PER_MINUTE*target_minutes) base_reward = FINAL_SUBSIDY_PER_MINUTE*target_minutes;`
    - With 2-minute blocks, the tail is 6×10^11 piconero = 0.6 XMR per block. It can be reduced by block-size penalties.
  - Official docs: "0.6 XMR per 2-minute block", "<1% inflation decreasing over time". Supply is "~18.293 million XMR + 0.6 XMR per 2 minutes" [7]. Moneropedia says the tail "commenced at the end of May 2022", "fixed at 0.6 XMR or less* per block" (*"Due to block size penalties") [8].
  - First tail block, checked on a block explorer (secondary) [9]:
    - Block 2,641,622 (2022-06-09 00:29:33 UTC) has coinbase outputs of 0.606682475281 XMR.
    - Block 2,641,623 (00:28:57 UTC) has 0.600332320000 XMR, which is 0.6 plus about 0.00033 in fees.
    - So the tail started at block 2,641,623 on 9 June 2022, not end of May. Moneropedia's date matches the earlier schedule estimate.
  - Inflation (derived):
    - Issuance is 0.6 × 720 blocks/day × 365.25 = 157,788 XMR/yr.
    - xmrchain.net `/api/emission` gives "coinbase" = 18,839,990.32 XMR at block 3,821,359 (read 2026-12-06) [9]. I assume this field is cumulative emission excluding fees; that is not confirmed.
    - That puts current tail inflation near 157,788 / 18.84M ≈ 0.84%/yr.
    - Subtracting tail blocks since 2,641,623 gives about 18.13M at tail start, so ≈0.87%/yr initially. This matches the commonly cited ~0.87% figure.
- **Proves / assumes:** No formal proof. The rationale is from Moneropedia [8]. "Miners need an incentive to mine." With a dynamic block size, "competition between miners will cause fees to decrease". If mining is unprofitable, miners stop, "reducing the security of the network." The tail "ensures that a dynamic block size and fee market can develop."
- **Strongest known attack / failure:** None specific to the tail found in getmonero.org docs or Moneropedia.
- **SRN should take / avoid:**
  - Monero's tail is constant-absolute, so its inflation rate falls toward 0 as 1/S. SRN's E_floor = ε·S is constant-percentage, so inflation never falls below ε. That is a stronger dilution commitment, and SRN must argue for it explicitly.
  - Take Monero's framing: the tail exists because the fee market alone, which SRN burns, will not pay for PoW security.

#### Other tail / issuance precedents (constant-absolute vs constant-percentage)
- **Dogecoin (constant absolute):** `GetDogecoinBlockSubsidy` returns `10000 * COIN` ("// Constant inflation") once `nHeight >= 6 * nSubsidyHalvingInterval`. Mainnet `nSubsidyHalvingInterval = 100000` (chainparams.cpp line 79), so this applies from block 600,000 [10].
- **Grin (constant absolute):** `consensus.rs` has `BLOCK_TIME_SEC = 60`, `GRIN_BASE = 1_000_000_000`, `REWARD = BLOCK_TIME_SEC * GRIN_BASE`. That is 60 grin per 60-second block, i.e. 1 grin per second, not 60 per second as the request assumed [11].
- **Solana (constant-percentage terminal rate; the closest precedent to SRN's ε·S):** In `anza-xyz/agave sdk/inflation/src/lib.rs` [12]:
  - `DEFAULT_INITIAL = 0.08`, `DEFAULT_TERMINAL = 0.015`, `DEFAULT_TAPER = 0.15`
  - `total(year) = max(initial * (1 - taper)^year, terminal)`
  - That is 8% tapering 15% per year to a permanent 1.5%/yr floor.
  - I did not verify that this is a percentage of total supply from Solana's docs page, which returned HTTP 429. It is UNVERIFIED from the docs, though the code's rate semantics imply it.
- **Cosmos SDK x/mint (percentage of supply, feedback on bonded ratio):** README [13]:
  - `NextAnnualProvisions = Inflation * totalSupply`
  - The inflation rate moves toward `GoalBonded`.
  - Defaults: `InflationMax 0.20`, `InflationMin 0.07`, `GoalBonded 0.67`, `inflation_rate_change 0.13`, `BlocksPerYear 6311520`, `MaxSupply "0"` (no cap).
  - These are SDK defaults. The Cosmos Hub's live parameters were not checked (UNVERIFIED).
  - This precedent shows percentage-of-supply issuance with a floor (InflationMin), steered by a participation target.
- **SRN should take / avoid:** Solana's terminal 1.5% and Cosmos's InflationMin 7% are working precedents for a constant-percentage floor. SRN can cite them instead of inventing the idea. Cosmos's bonded-ratio feedback is a model if SRN ever wants ε to respond to hashrate or participation.

#### Helium burn-and-mint equilibrium (BME) and Net Emissions (HIP-20)
- **What it is:** Users burn HNT to get Data Credits, which are pegged to USD. The protocol mints HNT on a schedule to service providers [14][15].
- **Mechanism:**
  - Samani (Multicoin Capital, "New Models for Utility Tokens", Feb 13, 2018) [16]:
    - Users "burn tokens", and "the protocol should mint X new tokens per time period, and allocate those tokens to service providers ratably".
    - Equilibrium is stated through price: "Price should increase if # of tokens burned > # of tokens of minted", and "decrease if # of tokens burned < # of tokens of minted".
    - So with fixed mint M per period and burn B, supply is stable when B = M, and price adjusts until it is.
    - Samani credits Factom: "Factom is the pioneer of the burn-and-mint equilibrium (BME) model."
  - HIP-20 "HNT Max Supply" (authors @jmfayal, @tjain-mcc, @rawrmaan; start date Nov 4, 2020) [14]:
    - It adds 2-year halvings of net issuance; the first halving cut issuance to 2.5M HNT/month on Aug 1, 2021.
    - It adds "Net Emissions": HNT burned for Data Credits is added to that epoch's mint, so "if 10 HNT were burned ... the system would mint 3,434 HNT instead of 3,424 HNT". These "do not add to the amount of HNT outstanding."
    - Net Emissions are capped at "34.24 HNT per epoch (1% of current issuance)" so that net burning can still happen: "Without deflation, BME ceases to function".
    - Burns pass through a smoothing "Net Emissions Pool" that releases 1/336 per epoch.
  - Current Helium docs [15]: epochs are now 24 hours, so the cap is "1,643.83561643 HNT" per day. Max supply was about 223,000,000 HNT when HIP-20 passed. The 1,643 figure in the request is right, but it comes from current docs, not from HIP-20's text.
- **Proves / assumes:** No proof. Stability depends on demand. HIP-20 itself notes the BME equilibrium "might be at an HNT price too low to incentivize people to buy Hotspots".
- **Strongest known attack / failure:** None searched in depth. Known structural issue (from HIP-20 text): if usage-driven burns are small, issuance dominates and the "equilibrium" is just inflation.
- **SRN should take / avoid:** SRN's "burn b·X, issue α·X" is a per-transaction BME with α/b < 1. Net Emissions is the inverse pattern: re-mint burned coin up to a cap. SRN should not re-mint burned coin. That would reopen the self-dealing loop, because re-minted burns become issuance a self-dealer can capture.

#### Ethereum post-Merge net issuance (data)
- **What it is:** Net ETH supply change since The Merge, Sep 15, 2022, 6:42:42 AM UTC, block 15,537,394 [2].
- **Data:**
  - At the Merge hour (2022-09-15T05:00Z), ultrasound.money's own series gives supply 120,520,222.34 ETH [17].
  - The low was about 120,064,500 ETH in April 2024 [18].
  - Dencun went live Mar 13, 2024, 1:55:35 PM UTC, epoch 269,568 [2]. Blob transactions pay a separate blob gas, and "less of the fee was burned" [18].
  - By February 2025, supply was back to the Merge level, 120,521,523 ETH, "around 383 ETH higher" (secondary: The Block, citing ultrasound.money) [18].
  - Live, read 2026-12-05 16:03 UTC (slot 15,805,217, block 26,565,049), from ultrasound.money `/api/v2/fees/eth-supply-parts` [17]:
    - executionBalancesSum 171,363,202.17 ETH
    - beaconBalancesSum 44,679,933.88 ETH
    - beaconDepositsSum 93,767,124.01 ETH
    - Derived supply = execution + beacon balances − beacon deposits = 122,276,012 ETH. That is +1,755,790 ETH (+1.46%) since the Merge.
    - The formula (subtract deposits to avoid double-counting the deposit contract) is my reading of ultrasound's "supply parts"; I did not confirm it in their docs.
- **Lesson for SRN:** Burn tracks demand for scarce base-layer space. When demand moved to a cheaper lane (blobs), L1 base fees collapsed and issuance dominated. Ethereum went from about −456k ETH net to about +1.76M ETH net. SRN's burn b·X depends on settled relay value X. With low usage, the tail ε·S sets net inflation, so "net deflation" is not a design property and should not be marketed as one.

#### Filecoin baseline minting (optional)
- **What it is:** Storage-mining rewards split between "Simple Minting" (30%), which is exponential decay, and "Baseline Minting" (70%), released only as network storage meets a baseline [19].
- **Mechanism:** The baseline starts at "2.5EiB, or 2.88888888EB" and grows "at an annual rate of 100%". If the network stays below the baseline, rewards are partly deferred [19]. I did not get the cumulative formula from that page.
- **SRN should take / avoid:** A precedent for usage-linked issuance, but tied to a hard-to-fake resource (proven storage). SRN's α·X is linked to payments, which are cheap to fake. That is why α < b is necessary there and not in Filecoin.

### Sources
[1] V. Buterin, E. Conner, R. Dudley, M. Slipper, I. Norden, A. Bakhta, "EIP-1559: Fee market change for ETH 1.0 chain", eips.ethereum.org, created 2019-04-13, sections Specification (`validate_block`, constants) and Security Considerations, https://eips.ethereum.org/EIPS/eip-1559 (raw: https://raw.githubusercontent.com/ethereum/EIPs/master/EIPS/eip-1559.md lines 150–195), accessed 2026-12-06. Verified: read primary.
[2] Ethereum.org, "The history of Ethereum", entries London, Paris (The Merge), Cancun-Deneb, https://ethereum.org/en/history/, accessed 2026-12-06. Verified: read primary (official site).
[3] T. Roughgarden, "Transaction Fee Mechanism Design for the Ethereum Blockchain: An Economic Analysis of EIP-1559", arXiv:2012.00854v1, 2020. §1.2 takeaways; Defs 5.14, 5.18, 5.21, 5.26; Thm 6.4, Cor 6.5, Remark 6.6, Thm 6.8, Thm 6.12; §7.6 and fn 45; Prop 8.1, Remarks 8.2–8.3, Prop 8.4. https://arxiv.org/abs/2012.00854, accessed 2026-12-06. Verified: read primary (full text).
[4] S. Leonardos, B. Monnot, D. Reijsbergen, S. Skoulakis, G. Piliouras, "Dynamical Analysis of the EIP-1559 Ethereum Fee Market", arXiv:2102.10567 (AFT 2021, secondary), https://arxiv.org/abs/2102.10567, accessed 2026-12-06. Verified: read abstract only.
[5] H. Chung, E. Shi, "Foundations of Transaction Fee Mechanism Design", SODA 2023, arXiv:2111.03151v3, §1.1.1 Thm 1.1; §1.1 Thms 1.2–1.4. https://arxiv.org/abs/2111.03151, accessed 2026-12-06. Verified: read primary (intro and theorem statements; proofs not read).
[6] Monero Project, `src/cryptonote_config.h` (lines 50–77) and `src/cryptonote_basic/cryptonote_basic_impl.cpp` (`get_block_reward`, lines 82–102), master branch, https://github.com/monero-project/monero, accessed 2026-12-06. Verified: read primary (source).
[7] Monero docs, "Technical specs", Emission section, https://docs.getmonero.org/technical-specs/, accessed 2026-12-06. Verified: read primary.
[8] Monero, Moneropedia "Tail emission", https://getmonero.org/resources/moneropedia/tail-emission.html, accessed 2026-12-06. Verified: read primary.
[9] xmrchain.net block explorer API, `/api/block/2641622`, `/api/block/2641623`, `/api/emission`, https://xmrchain.net/, accessed 2026-12-06. Verified: secondary (third-party explorer data).
[10] Dogecoin Core, `src/dogecoin.cpp` `GetDogecoinBlockSubsidy` (lines 124–147); `src/chainparams.cpp` line 79, https://github.com/dogecoin/dogecoin, accessed 2026-12-06. Verified: read primary (source).
[11] Grin, `core/src/consensus.rs` lines 28, 40, 43, https://github.com/mimblewimble/grin, accessed 2026-12-06. Verified: read primary (source).
[12] Anza, `agave/sdk/inflation/src/lib.rs` (constants lines 34–38; `total()` lines 93–98), https://github.com/anza-xyz/agave, accessed 2026-12-06. Verified: read primary (source); docs page not reachable (HTTP 429).
[13] Cosmos SDK, `x/mint/README.md` (NextAnnualProvisions; Parameters table), https://github.com/cosmos/cosmos-sdk/blob/main/x/mint/README.md, accessed 2026-12-06. Verified: read primary.
[14] J. Fayal, T. Jain, rawrmaan, "HIP-20: HNT Max Supply", Helium HIP repo, 2020, sections Detailed Explanation / Net Emissions / Rationale, https://github.com/helium/HIP/blob/main/0020-hnt-max-supply.md, accessed 2026-12-06. Verified: read primary.
[15] Helium docs, "HNT Token" (Max Supply, Burn and Mint, Net Emissions), https://docs.helium.com/tokens/hnt-token/, accessed 2026-12-06. Verified: read primary (official docs).
[16] K. Samani, "New Models for Utility Tokens", Multicoin Capital, Feb 13, 2018, BME section, https://multicoin.capital/2018/02/13/new-models-utility-tokens/, accessed 2026-12-06. Verified: read (secondary to Factom's original design).
[17] ultrasound.money API, `/api/v2/fees/supply-since-merge` (first hourly points; endpoint stale at block 15,935,575) and `/api/v2/fees/eth-supply-parts` (live), https://ultrasound.money/, accessed 2026-12-05/06. Verified: primary dashboard data; supply derivation is mine.
[18] The Block, "Ethereum supply climbs to pre-Merge upgrade levels; analysts point to Dencun 'blob' update", 2025-02-05, https://www.theblock.co/news/ecosystems/2025-02-05-ethereum-supply-climbs-to-pre-merge-upgrade-levels-analysts-point-to-dencun-blob-update-338964, accessed 2026-12-06. Verified: secondary.
[19] Filecoin spec, "Minting Model", https://spec.filecoin.io/systems/filecoin_token/minting_model/, accessed 2026-12-06. Verified: read primary.

### Not found / unverified
- The exact theorem statements and step-size thresholds in Leonardos et al. I read the abstract only. The AFT 2021 venue comes from search snippets, not from the paper.
- The Monero tail start block. Block 2,641,623 is from explorer data [9], not from an official Monero source. getmonero.org says "end of May 2022" [8]. Initial and current inflation (~0.87% falling to ~0.84%) are my arithmetic. I assume the explorer's "coinbase" field means emission excluding fees, which is not confirmed.
- I did not find Monero's original tail-emission proposal or discussion (e.g. a 2014–2015 dev post); I only checked Moneropedia for the rationale.
- Factom's original BME design document was not opened; the claim comes via Samani [16].
- I did not open Solana's docs on inflation semantics (HTTP 429). Cosmos Hub live inflation parameters were not checked; only SDK defaults are confirmed.
- I did not check Polkadot's ideal-staking inflation model or its later changes.
- I did not confirm ultrasound.money's supply formula in their docs. Etherscan's ether supply chart was not checked (it needs an API key or JS).
- Filecoin's cumulative baseline-minting formula (effective network time) was not on the page I read.

### Top claims for SRN
1. EIP-1559 base fee rule: ±(parent_fee · |used − target| / target / 8) per block, with target = gas_limit / 2, so at most ±12.5%. The base fee is burned and only the tip goes to the producer [1].
2. Roughgarden proves the 1559 mechanism is MMIC, OCA-proof, and UIC unless the base fee is "excessively low". The burn is what makes fake transactions cost (r + µ) per gas and what blocks off-chain evasion. Paying the base fee back to the producer is equivalent to a first-price auction, and burning a fraction α acts like a fully burned fee α times as large [3]. For SRN this means α·X issued to relays cuts the effective burn to (b − α)·X.
3. Chung & Shi: with a finite block, no non-trivial TFM is both UIC and 1-SCP. Even with an infinite block, any UIC + 1-SCP TFM pays the miner nothing [5]. Paying relays out of user-driven value cannot be fully collusion-proof, so SRN must treat α < b as a bounded leak, not a guarantee.
4. Monero's tail is constant-absolute: FINAL_SUBSIDY_PER_MINUTE = 3×10^11 piconero, i.e. 0.6 XMR per 120-second block, from block 2,641,623 (9 Jun 2022). Inflation is about 0.87%/yr and falling [6][7][9]. Solana's terminal 1.5%/yr [12] and Cosmos x/mint's percentage-of-supply provisions with a 7% minimum [13] are precedents for SRN's constant-percentage tail.
5. Ethereum's burn shrank supply only while L1 demand was high: about −456k ETH at the April 2024 low. After Dencun moved demand to blobs, supply returned to the Merge level by Feb 2025 [18], and by Dec 2026 it is about +1.76M ETH (+1.46%) (derived) [17]. In SRN, the tail ε·S will set net inflation whenever relay usage is low.
6. Helium's HIP-20 caps the re-minting of burned HNT at 34.24 HNT per epoch (now 1,643.84 HNT per day) to keep BME deflationary [14][15]. SRN should not re-mint burned coin, because that reopens the self-dealing loop.

---

## 7. Identity, discovery, attestation, agent protocols, llmscan, prompt injection (item 7)

Research pass E. All sources accessed 2026-12-06. "read primary" means I opened the primary text (PDF, spec source or official page) and read the cited passage myself. Many abstracts and PDFs were fetched with curl and read as extracted text.

Bottom line for SRN:
- None of the agent protocols I read uses post-quantum crypto. That covers A2A 1.0, MCP 2026-07-28, x402 v2, AP2 v0.2, ACP, and Visa TAP. All of them rest on TLS plus ECDSA (P-256 or secp256k1), Ed25519 or RSA.
- Every shipping TEE attestation chain I checked signs with classical ECDSA: Intel SGX/TDX use P-256, while AMD SEV-SNP and the NVIDIA H100 identity key use P-384. Post-quantum signing exists only at the standards and root-of-trust layer: SPDM 1.4 and Caliptra 2.x's Adams Bridge block. None of the CPU vendors' quote formats has it yet.
- LLMScan is a white-box detector. A third party cannot run it on a model it cannot inspect.

---

#### W3C Decentralized Identifiers (DIDs) and did:key
- **What it is:** A W3C data model for identifiers that resolve to a DID document. The document lists verification methods (public keys) and service endpoints. No CA is involved: the method decides how a DID resolves.
- **Mechanism:**
  - DID v1.0 became a W3C Recommendation on 19 July 2022 [1].
  - DID v1.1 is a W3C Candidate Recommendation Snapshot dated 05 March 2026. It is not yet a Recommendation [2].
  - `did:key` (W3C CCG "The did:key Method v0.9", a CCG draft and not a W3C standard) encodes a public key directly in the identifier as a multibase/multicodec "Multikey". Resolving the DID re-derives the document from the key, so the identity is the key itself. This matches SRN's "identity = key" idea.
  - The did:key v0.9 text lists only classical key types: Ed25519 (0xed), X25519, P-256 (0x1200), P-384 (0x1201) and secp256k1. It has no ML-DSA or SLH-DSA multicodec [3].
- **PQ status:**
  - The W3C VC Working Group published "Quantum-Resistant Cryptosuites v1.0" as a First Public Working Draft on 16 June 2026, on the Recommendation track [4]. It defines Data Integrity cryptosuites `mldsa44-rdfc-2024`, `mldsa44-jcs-2024`, `mldsa44-sd-2024`, `slhdsa128-*-2024` and `falcon512-*-2024`. It also references the ML-DSA-44/65/87 and SLH-DSA-SHA2-128s/192s/256s parameter sets.
  - Its predecessor is the CCG "Quantum-Safe Cryptosuites v0.3", a Final Community Group Report dated 22 April 2026 and not standards-track [5]. A search snippet says it is labelled "experimental, do not use it in any production setting". I saw that wording only in the snippet, not in the page I fetched.
  - Conclusion: PQ verification-method types exist only in drafts. Nothing PQ is in a W3C Recommendation, and nothing PQ is in did:key v0.9.
- **Proves / assumes:** DID Core is only a data model. Security depends entirely on the DID method, for example ledger-anchored methods or did:key's self-certification. did:key has no rotation and no revocation: the key is the identifier for good.
- **Strongest known attack / failure:** No attack on DID Core itself turned up. The structural weakness is that did:key cannot rotate keys, so a compromised key means a burned identity. That is my analysis of the method design, not a sourced incident. Where I looked: the DID 1.0/1.1 and did:key spec pages.
- **SRN should take / avoid:**
  - Take the self-certifying form: identifier = H(ML-DSA public key), the S/Kademlia static-puzzle style. If SRN wants interop, it can say this is analogous to did:key.
  - Do not claim W3C-standard PQ DID support. The only PQ cryptosuites are a June 2026 FPWD and a CCG report, and neither is in did:key.
  - SRN identities need explicit rotation and revocation, which did:key lacks.
- **Sources:**
  1. W3C, "Decentralized Identifiers (DIDs) v1.0", W3C Recommendation 19 July 2022, status header, https://www.w3.org/TR/did-1.0/, accessed 2026-12-06. Verified: read primary (status line).
  2. W3C, "Decentralized Identifiers (DIDs) v1.1", W3C Candidate Recommendation Snapshot 05 March 2026, status header, https://www.w3.org/TR/did-1.1/, accessed 2026-12-06. Verified: read primary (status line).
  3. W3C CCG, "The did:key Method v0.9", draft community group report, key-type sections (multicodec values), https://w3c-ccg.github.io/did-key-spec/, accessed 2026-12-06. Verified: read primary (grep of full text for key types; no ML-DSA/SLH-DSA/Falcon found).
  4. W3C VC WG, "Quantum-Resistant Cryptosuites v1.0", First Public Working Draft 16 June 2026, cryptosuite table, https://www.w3.org/TR/vc-di-quantum-resistant-1.0/, accessed 2026-12-06. Verified: read primary (status line and cryptosuite identifiers).
  5. W3C CCG, "Quantum-Safe Cryptosuites v0.3", Final Community Group Report 22 April 2026, https://www.w3.org/community/reports/credentials/CG-FINAL-di-quantum-safe-20260422/, accessed 2026-12-06. Verified: read primary (status line and identifiers); the "experimental" wording comes from the search snippet only.

#### Kademlia (Maymounkov & Mazières, IPTPS 2002)
- **What it is:** A DHT whose distance between IDs is the bitwise XOR. Each node keeps k-buckets of contacts at each distance range, and lookups run iteratively in parallel.
- **Mechanism:**
  - Keys and node IDs are 160-bit. The distance is d(x,y) = x XOR y. The metric is symmetric and satisfies the triangle inequality [1, §2].
  - For each 0 ≤ i < 160, a node keeps a list of ⟨IP address, UDP port, Node ID⟩ triples for nodes at distance between 2^i and 2^(i+1). These lists are the "k-buckets", with k a system-wide parameter such as k = 20 [1, §2.1].
  - Eviction rule: when a full bucket hears from a new node, it pings its least-recently seen node. If that node responds, the old node is kept (moved to the tail) and the new contact is discarded. "Live nodes are never removed from the list."
  - Lookup sends FIND_NODE to α nodes in parallel ("α is a system-wide concurrency parameter, such as 3") and recurses on the k closest nodes learned [1, §2.2].
- **Proves / assumes:** The paper claims provable consistency and performance in a fault-prone environment, assuming random, uniformly distributed node IDs. Two reasons for preferring old contacts:
  1. Gnutella traces (Saroiu et al.) show "the longer a node has been up, the more likely it is to remain up another hour."
  2. "A second benefit of k-buckets is that they provide resistance to certain DoS attacks. One cannot flush nodes' routing state by flooding the system with new nodes." [1, §2.1]

  This is the paper's only anti-flooding/Sybil-style argument. It does not stop an attacker who **chooses** IDs or who waits through churn and restarts.
- **Strongest known attack / failure:** Eclipse attacks on deployed Kademlia variants: Ethereum discv4 [E-eclipse 2] and IPFS/libp2p [E-eclipse 3]. Both depend on free node-ID generation. See the eclipse-attacks item below.
- **SRN should take / avoid:**
  - Take XOR routing, α-parallel lookups and the "prefer old live contacts" bucket rule.
  - Do not rely on that rule alone. It does not survive restarts, where tables start empty, or attackers who choose IDs.
- **Sources:**
  1. P. Maymounkov, D. Mazières, "Kademlia: A Peer-to-peer Information System Based on the XOR Metric", IPTPS 2002 (LNCS 2429, pp. 53–65 per the S/Kademlia reference list), §2.1 "Node state" and §2.2 "Kademlia protocol", https://www.scs.stanford.edu/~dm/home/papers/kpos.pdf, accessed 2026-12-06. Verified: read primary.

#### S/Kademlia (Baumgart & Mies, ICPADS 2007)
- **What it is:** A hardened Kademlia. It adds crypto puzzles for node-ID generation, signed messages, a sibling list and lookups over d disjoint paths.
- **Mechanism:**
  - **Node ID:** the hash of a public key, so no other node can steal or fake the ID [1, §4.1].
  - **Static puzzle:** generate a key pair until P = H(H(pub)) has c1 leading zero bits, then NodeID := H(pub). This "impedes that the nodeId can be chosen freely", which counters eclipse attacks.
  - **Dynamic puzzle:** find X such that H(NodeID ⊕ X) has c2 leading zero bits. This "ensures that it is complex to generate a huge amount of nodeIds", which counters Sybil attacks.
  - c1 is fixed. c2 "can be modified or extended over time when computational resources become cheaper". Verification is O(1), while puzzle creation is O(2^c1 + 2^c2) [1, §4.1, Fig. 3].
  - **Signatures:** "weak" signatures cover IP, port and a timestamp; "strong" signatures cover the full message [1, §4.1].
  - **Disjoint paths:** a lookup succeeds if at least one of d disjoint paths is free of adversarial nodes. The success probability is P = Σ_i h_i · (1 − (1 − (1−m)^i)^d), where m is the adversarial fraction and h_i is the path-length distribution [1, §3.1].
  - **Sibling list:** each node keeps a list of s siblings, the nodes responsible for a key. Table 1 gives the probability of an incomplete sibling list, for example s = 16, c = 2.0 → 0.6600·10^−3 [1, §4.2].
- **Proves / assumes:**
  - Simulation in OverSim with N = 10000, k = 16, s = 16 and d ∈ {1, 2, 4, 8}. The authors conclude "d = 4..8 with a k = 8..16 is a good choice" [1, §5].
  - Headline: "even with 20% of adversarial nodes still 99% of all lookups are successful if disjoint paths are used" [1, §7]. This is a simulation result under their adversary model, in which adversaries return false routing information. It is not a proof.
  - The defence assumes puzzles cost the attacker enough relative to honest joins. Puzzles only rate-limit an attacker with real compute.
- **Strongest known attack / failure:** I found no break of S/Kademlia specifically (looked in the IPFS and Ethereum eclipse papers). The obvious limit, which is my inference: a static puzzle costs one-time work, so a funded attacker can precompute many IDs. The IPFS attack precomputed 146 billion IDs (see the eclipse-attacks item).
- **SRN should take / avoid:**
  - Take: NodeID = SHA3(ML-DSA pk) with a static puzzle, a dynamic puzzle whose cost can be raised, d-disjoint-path lookups with d = 4..8, and signed RPCs.
  - Because SRN already runs PoW, SRN could make the dynamic puzzle depend on a recent block hash, so IDs cannot be precomputed. This is my design suggestion; S/Kademlia does not include it.
  - ML-DSA-65 signatures are 3309 bytes per SPDM's table (see the TEE item), against 64 bytes for ECDSA. "Strong signature on every RPC" therefore has a real bandwidth cost.
- **Sources:**
  1. I. Baumgart, S. Mies, "S/Kademlia: A Practicable Approach Towards Secure Key-Based Routing", ICPADS 2007 (P2P-NVE workshop), §3.1, §4.1 Fig. 3, §4.2 Table 1, §5, §7, https://telematics.tm.kit.edu/publications/Files/267/SKademlia_2007.pdf, accessed 2026-12-06. Verified: read primary.

#### Eclipse attacks (Bitcoin 2015, Ethereum 2018, IPFS 2022) — PRIORITY
- **What it is:** An attacker takes over all of a victim's peer connections, so the victim sees only the attacker's view of the network.
- **Mechanism and numbers:**
  - **Bitcoin** (Heilman, Kendler, Zohar, Goldberg, USENIX Security 2015) [1]:
    - The attacker fills the victim's `tried`/`new` address tables, then waits for the victim to restart.
    - Exact numbers: "an infrastructure attacker with 32 distinct /24 IP address blocks (8192 address total), or a botnet of 4600 bots, can always eclipse a victim with at least 85% probability; this is independent of the number of nodes in the network. Moreover, 400 bots sufficed in tests on our live bitcoin nodes." [1, §1]
    - Countermeasures [1, §7]: (1) deterministic random eviction; (2) random selection; (3) test-before-evict; (4) feeler connections; (5) anchor connections; (6) more buckets; (7) more outgoing connections, where 12 instead of 8 moves success from f^8 to f^12 and 50% success then needs 46 groups or 11796 bots; (8) ban unsolicited ADDR messages; (9) diversify incoming connections.
    - Countermeasures 1, 2 and 6 were deployed in bitcoind v0.10.1; a patch implemented 3 and 4.
  - **Ethereum** (Marcus, Heilman, Goldberg, IACR ePrint 2018/236) [2]:
    - "Our attacks can be launched using only two hosts, each with a single IP address." [2, abstract]
    - Root cause: a node ID was a 512-bit (64-byte) ECDSA (secp256k1) public key. Geth before v1.8 allowed "an unlimited number of Ethereum nodes, each with a different ECDSA public key, from the same single machine with the same single IP address". The attacker "can trivially create thousands of Ethereum node IDs in seconds" [2, §I].
    - Discovery was Kademlia-like: 256 buckets, k = 16, distance taken over SHA3(node ID). Bucket placement was predictable, so the attacker chose IDs the victim was more likely to connect to [2, §II].
    - Main recommendation: "stop using ECDSA public keys as the sole node identifier; a combination of IP address and public key should be used instead." Several countermeasures shipped in geth 1.8 (14 February 2018). The bugs were disclosed on 9 January 2018 [2, §I].
  - **IPFS** (Prünster, Marsalek, Zefferer, USENIX Security 2022, "Total Eclipse of the Heart – Disrupting the InterPlanetary File System") [3]:
    - The attack exploits a conceptual flaw in libp2p: the connection manager plus Kademlia routing-table poisoning with pre-generated IDs. It was assigned CVE-2020-10937, disclosed with Protocol Labs in October 2020 and mitigated in IPFS 0.5+.
    - Costs: the up-front cost is "pre-generating 146bn identifiers, which occupy 29TB of disk space". That means under €600 of disks plus about €1000 for a machine, so the up-front cost is under €2000. The running cost is €0.031 per hour per VM (4 cores, 16 GB).
    - Results: "less than an hour to eclipse an average node with 75% probability". Estimated cost is about €2000 for a single node and about €2100 for all 3000 reachable DHT nodes [3, §5, Eqs. 5–6]. These cost figures are the authors' model-based estimates.
    - Against go-ipfs 0.5, bootstrap nodes took "several days" to fully eclipse [3, §6].
- **Proves / assumes:** All three attacks need only that the victim accepts unsolicited inbound connections or addresses, and either restarts or churns. The cheaper attacks (Ethereum, IPFS) also need IDs that are free or cheap to mint.
- **Strongest known attack / failure:** The three attacks above. Ethereum's attack is the cheapest: two hosts with one IP each.
- **SRN should take / avoid:**
  - **Avoid** "ID = public key, free to generate". That is exactly the Ethereum flaw, and an ML-DSA key is just as cheap to generate as an ECDSA key.
  - Bind IDs to cost (S/Kademlia puzzles) and limit IDs per IP or /24.
  - Take Bitcoin's countermeasures 1–5: deterministic eviction, test-before-evict, feeler connections, anchor connections that persist across restarts, and random selection. Also use disjoint lookups.
  - Relay operators earn coins, so eclipsing a payer or payee is directly profitable. An eclipsed node can be shown a fake chain and accept a stale channel close. Channel watchtower and refund logic must assume a node can be eclipsed.
- **Sources:**
  1. E. Heilman, A. Kendler, A. Zohar, S. Goldberg, "Eclipse Attacks on Bitcoin's Peer-to-Peer Network", 24th USENIX Security Symposium 2015, pp. 129–144, §1 (numbers) and §7 (countermeasures), https://www.usenix.org/system/files/conference/usenixsecurity15/sec15-paper-heilman.pdf, accessed 2026-12-06. Verified: read primary.
  2. Y. Marcus, E. Heilman, S. Goldberg, "Low-Resource Eclipse Attacks on Ethereum's Peer-to-Peer Network", IACR ePrint 2018/236, abstract, §I, §II.B–D. Abstract read at https://eprint.iacr.org/2018/236; the PDF came from https://www.cs.bu.edu/~goldbe/projects/eclipseEth.pdf because the ePrint PDF was behind a Cloudflare challenge. Accessed 2026-12-06. Verified: read primary.
  3. B. Prünster, A. Marsalek, T. Zefferer, "Total Eclipse of the Heart – Disrupting the InterPlanetary File System", 31st USENIX Security Symposium 2022, pp. 3735–3752, abstract and cost-model section, https://www.usenix.org/system/files/sec22-prunster.pdf, accessed 2026-12-06. Verified: read primary.

#### Agent protocols and their crypto — PRIORITY
- **What it is:** The current interoperability and payment standards for AI agents. The question for SRN is whether any of them uses PQ crypto. **None does.**
- **Mechanism (per protocol):**
  - **A2A (Agent2Agent):**
    - Latest released spec is 1.0.0. GitHub releases: v1.0.0 on 2026-03-12 and v1.0.1 on 2026-05-28 [1][2].
    - Discovery is at `https://{server_domain}/.well-known/agent-card.json` (§8.2), registered in §14.3.
    - Transport: "Production deployments MUST use encrypted communication (HTTPS for HTTP-based bindings, TLS for gRPC) ... (TLS 1.3+ recommended)" (§7.1).
    - Security schemes (§4.5): API key, HTTP auth, OAuth2 (authorization-code, client-credentials and device-code flows), OpenID Connect and mutual TLS.
    - Agent Cards "MAY be digitally signed using JSON Web Signature (JWS) (RFC 7515)", after canonicalization with JCS (RFC 8785) (§8.4–8.4.2). The `alg` examples are "ES256", "RS256". No PQ algorithm is mentioned anywhere in the spec (grep for ML-DSA/quantum returned nothing).
    - The Linux Foundation launched the A2A project on 23 June 2025 at Open Source Summit NA, seeded by Google's donation [3].
  - **MCP (Model Context Protocol):**
    - The latest revision is **2026-07-28**: `modelcontextprotocol.io/specification/latest` redirects there, and the schema has `LATEST_PROTOCOL_VERSION = "2026-07-28"` [4]. The previous revision was 2025-11-25.
    - Transports: stdio (newline-delimited) and Streamable HTTP. In 2026-07-28 Streamable HTTP loses protocol-level sessions (`Mcp-Session-Id`) and the initialize handshake, because MCP became stateless [4, changelog].
    - Authorization is OPTIONAL. When used, it is OAuth 2.1 (draft-ietf-oauth-v2-1-13) with Resource Indicators (RFC 8707, MUST), PKCE and Client ID Metadata Documents (SHOULD). Dynamic client registration is deprecated, and RFC 9207 `iss` validation is new [4, basic/authorization].
    - MCP defines no signing algorithm of its own. Its crypto is whatever TLS and the OAuth server use.
  - **x402 (Coinbase):**
    - Protocol version 2 is in `coinbase/x402/specs`. The server sends HTTP 402 with a `PAYMENT-REQUIRED` header, and the client retries with a `PAYMENT-SIGNATURE` header [5].
    - EVM "exact" scheme: EIP-3009 `transferWithAuthorization`, with a 65-byte signature over EIP-712 typed data. That is secp256k1 ECDSA. Permit2 is the fallback for other ERC-20 tokens [5, scheme_exact_evm.md].
    - Solana uses Ed25519. Sign-in-with-X uses `eip191` or `ed25519`. The HTTP-message-signatures extension lists `ed25519`, `ecdsa-p256-sha256` and `rsa-pss-sha512` [5].
    - A grep of all 49 spec .md files found zero hits for ML-DSA, quantum, Dilithium, Falcon or SPHINCS.
  - **AP2 (Google, "Agentic Payment Protocol" v0.2):**
    - Mandates (Checkout Mandate, Payment Mandate) are SD-JWTs (RFC 9901) with key binding (KB-JWT), presented over OpenID4VP. Every example uses `"alg": "ES256"` with `"crv": "P-256"`, and `sd-jwt_alg_values` is `["ES256"]` [6].
    - The spec requires the Checkout JWT to be "signed using a digital signature scheme (e.g., ECDSA) and not a deterministic signature (e.g., Ed25519)" to prevent rainbow-table guessing of the hashed checkout (specification.md).
    - No PQ algorithms appear.
  - **ACP (Agentic Commerce Protocol):**
    - "Maintained by OpenAI and Stripe", in beta, with dated spec versions 2025-09-29 through 2026-04-17 [7].
    - Authentication is `Authorization: Bearer`, plus a `Signature` header over canonical JSON. "Server advertises acceptable signature algorithms (e.g., Ed25519, ES256) out-of-band" (rfc.delegate_payment.md). TLS 1.3 MUST be used, webhooks use HMAC, and card payments use 3DS2.
    - No PQ algorithms appear.
  - **Visa Trusted Agent Protocol** (repo created 2025-10-10): agents sign HTTP requests with RFC 9421 HTTP Message Signatures. The docs name Ed25519 [8].
  - **Mastercard Agent Pay:** per Mastercard and Cloudflare, it supports Web Bot Auth, which is RFC 9421 with Ed25519 verification at Cloudflare [9]. This is a secondary source and I read only the search summary.
- **Proves / assumes:**
  - Every protocol assumes the WebPKI (TLS certificates), OAuth servers or blockchain keys as roots of trust. Their security is classical: ECDLP (P-256, secp256k1, Ed25519) or RSA.
  - None separates "who the agent is" from "what the LLM decided". AP2's mandates come closest, because a user-signed mandate bounds what the agent may spend.
- **Strongest known attack / failure:** No protocol-level crypto break found. The quantum exposure is structural: every signature and key exchange is ECC or RSA, so these protocols are vulnerable to harvest-now/forge-later with a CRQC. That is my inference from the algorithm lists. Where I looked: the full spec texts of A2A, x402, AP2 and ACP, plus the MCP auth and transport pages.
- **SRN should take / avoid:**
  - SRN is genuinely differentiated here: no agent protocol has a PQ option.
  - Interop is still worth having. SRN could publish an A2A-style Agent Card signed with ML-DSA under a JWS `alg` such as the IETF JOSE ML-DSA draft identifiers. I did not verify those identifiers in this session.
  - Take AP2's idea of a user-signed mandate bounding agent spend. It fits SRN's rule "the LLM never sets payment amounts".
  - Take x402's simple 402 challenge/response for pay-per-call, but carried over SRN channels with hash-chain tokens instead of EIP-3009.
- **Sources:**
  1. A2A Project (Linux Foundation), "Agent2Agent (A2A) Protocol Specification" (Latest Released Version 1.0.0), §4.5, §7.1, §8.2, §8.4–8.4.3, §14.3, https://github.com/a2aproject/A2A/blob/main/docs/specification.md (also https://a2a-protocol.org/latest/specification/), accessed 2026-12-06. Verified: read primary.
  2. GitHub releases API, a2aproject/A2A (v1.0.0 published 2026-03-12; v1.0.1 published 2026-05-28), https://github.com/a2aproject/A2A/releases, accessed 2026-12-06. Verified: read primary.
  3. Linux Foundation, "Linux Foundation Launches the Agent2Agent Protocol Project to Enable Secure, Intelligent Communication Between AI Agents", press release, June 23 2025, https://www.linuxfoundation.org/press/linux-foundation-launches-the-agent2agent-protocol-project-to-enable-secure-intelligent-communication-between-ai-agents, accessed 2026-12-06. Verified: secondary (search summary of the press release and news coverage; date confirmed by several outlets).
  4. Model Context Protocol, Specification 2026-07-28: changelog.mdx, basic/transports/index.mdx, basic/authorization/index.mdx, schema.ts, https://github.com/modelcontextprotocol/modelcontextprotocol/tree/main/docs/specification/2026-07-28 and https://modelcontextprotocol.io/specification/2026-07-28, accessed 2026-12-06. Verified: read primary.
  5. Coinbase, "x402 Protocol Specification" (Protocol Version 2), specs/x402-specification-v2.md, specs/transports-v2/http.md, specs/schemes/exact/scheme_exact_evm.md, specs/extensions/http-message-signatures.md, specs/extensions/sign-in-with-x.md, https://github.com/coinbase/x402/tree/main/specs, accessed 2026-12-06. Verified: read primary (all 49 spec .md files grepped).
  6. Google, "Agentic Payment Protocol (AP2) v0.2": docs/ap2/specification.md (Payment Mandate section), agent_authorization.md, checkout_mandate.md, payment_mandate.md, security_and_privacy_considerations.md, https://github.com/google-agentic-commerce/AP2, accessed 2026-12-06. Verified: read primary.
  7. OpenAI & Stripe, "Agentic Commerce Protocol": README.md, rfcs/rfc.delegate_payment.md, rfcs/rfc.agentic_checkout.md, rfcs/rfc.delegate_authentication.md, https://github.com/agentic-commerce-protocol/agentic-commerce-protocol, accessed 2026-12-06. Verified: read primary.
  8. Visa, "Trusted Agent Protocol", README and component READMEs, https://github.com/visa/trusted-agent-protocol, accessed 2026-12-06. Verified: read primary (grep for algorithms: Ed25519 only).
  9. Cloudflare, "Securing agentic commerce: helping AI Agents transact with Visa and Mastercard", https://blog.cloudflare.com/secure-agentic-commerce/; Mastercard, "agentic commerce framework", 2025, https://www.mastercard.com/global/en/news-and-trends/stories/2025/agentic-commerce-framework.html, accessed 2026-12-06. Verified: secondary (search summary only).

#### TEE remote attestation signature algorithms — PRIORITY
- **What it is:** Hardware-rooted evidence that code runs in an enclave, CVM or GPU. A relying party verifies a signed quote or report against a vendor certificate chain.
- **Mechanism (exact algorithms):**
  - **Intel SGX DCAP:**
    - Quote v3 header field "Attestation Key Type": "Supported values: 2 (ECDSA-256-with-P-256 curve)". Value "3 (ECDSA-384-with-P-384 curve)" is marked "(Note: currently not supported)" [1, App. A].
    - The enum in the same document reads `SGX_ALG_ECDSA_P256 = 2`, `SGX_ALG_ECDSA_P384 = 3`.
    - The ISV enclave report signature, the attestation public key and the QE Report signature (made by the PCK, the Provisioning Certification Key) are all 64-byte ECDSA P-256 [1].
    - The document is dated September 2026.
  - **Intel TDX:**
    - Quote v4 (and v5) "Attestation Key Type": "2 (ECDSA-256-with-P-256 curve)". Value 3 (P-384) is "currently not supported". TEE type 0x81 means TDX [2, App. A.3.1].
    - The Quote Signature, ECDSA Attestation Key and QE Report signature are all ECDSA P-256 [2, A.3.5–A.3.8].
    - The document is dated July 2026.
    - TDX quotes are produced by an SGX-based TD Quoting Enclave. That comes from secondary search snippets of Intel's TDX enabling guide, so it is UNVERIFIED in the primary.
  - **AMD SEV-SNP:**
    - The SNP Firmware ABI Specification, publication 56860, Rev 1.60 (Nov 2026), Appendix B, Table 152, lists exactly one signing algorithm: "ECDSA P-384 with SHA-384 — 1h. All other encodings are reserved." Curve P-384 is encoding 2h [3].
    - The attestation report carries a SIGNATURE_ALGO field at offset 34h.
    - Reports are signed by the VCEK, a chip-unique key derived from chip secrets plus TCB_VERSION. Alternatively they are signed by the VLEK, "a versioned ... ECDSA P-384 signing key certified by AMD", which is derived from a seed held by AMD's KDS for enrolled cloud providers [3, §3.7].
    - New in ABI 1.59/1.60: the CSVCEK, whose certificate chain is DICE-derived and "follow[s] the formats described in Caliptra 1.x". Its Subject Public Key Info is "ECDSA on curve P-384" [3, VCEK section and Appendix].
  - **NVIDIA H100:**
    - "Device Identity Certificate (signed with a device-unique ECC-384 key pair)". The private Identity Key "is burned into fuses of each H100", and "all copies of these private keys are destroyed during the manufacturing process" [4, "Attesting the GPU"].
    - Evidence is signed by an Attestation Key, which is "generated deterministically at each full chip reset". Its certificate is signed by the device identity key [4].
    - The whitepaper does not state the AK's algorithm. The driver uses SPDM for authentication, attestation and key exchange.
- **PQ roadmap:**
  - **SPDM 1.4.0 (DMTF DSP0274),** published 2025-05-15. It adds ML-DSA-44/65/87 (SigLen 2420 / 3309 / 4627 bytes), SLH-DSA (e.g. SHA2-128s) and ML-KEM (including ML-KEM-1024) [5]. The DMTF overview states "No hybrid support in SPDM 1.4", and every PQ category is negotiated singly [6]. GPUs and NICs attest over SPDM, so this is the standards path for PQ device attestation.
  - **Caliptra 2.x root of trust (CHIPS Alliance, used by AMD/Google/Microsoft/NVIDIA):** the Adams Bridge accelerator "only supports ML-DSA-87 parameter set", chosen because of CNSA 2.0 Level-5. It supports keygen, sign and verify, and has a PCR_SIGN flow [7].
  - A Thales brief (secondary) says Caliptra 2.0 adds ML-DSA-87 "in addition to ECDSA" for attestation and firmware signing.
  - A 2025 ePrint, 2025/009, reportedly extracts Adams Bridge ML-DSA keys by correlation power analysis "using only 10,000 power traces". I saw that only in a search snippet, so it is UNVERIFIED.
  - **Intel:** a newsroom opinion piece by Mike Ferron-Jones (undated) says Diamond Rapids "will be the last to include Intel SGX", and that Intel will invest in TDX enhancements including "post-quantum cryptography and enhanced attestation". It names no algorithm and no date [8]. The DCAP docs dated July and September 2026 still list only P-256 [1][2].
  - **AMD:** SNP ABI 1.60 (Nov 2026) still reserves every signing algorithm except ECDSA P-384 [3]. I found no AMD statement on ML-DSA for SNP reports.
- **Proves / assumes:** Each chain assumes the vendor root CA and device-fused keys are uncompromised, that firmware TCB versions are current, and that ECDLP is hard. Every one of these attestation signatures can be forged by a CRQC.
- **Strongest known attack / failure:** I did not research TEE breaks in this session; that is out of scope here. On algorithms: all current quote and report signatures are classical ECDSA, P-256 for Intel and P-384 for AMD and NVIDIA.
- **SRN should take / avoid:**
  - If SRN ever uses TEE attestation, for example to prove a relay is not self-dealing, its "no ECC" rule breaks. Intel, AMD and NVIDIA evidence is ECDSA-only today. Treat attestation as an optional, classical-only side channel, or wait for SPDM 1.4 or Caliptra ML-DSA-87 in shipping parts.
  - Do not cite TEE attestation as a PQ trust anchor.
- **Sources:**
  1. Intel, "Intel SGX Data Center Attestation Primitives: ECDSA Quote Library API", September 2026, Appendix "Quote Format" (Attestation Key Type; Tables 6–7 ECDSA P-256 Signature/Public Key), https://download.01.org/intel-sgx/latest/dcap-latest/linux/docs/Intel_SGX_ECDSA_QuoteLibReference_DCAP_API.pdf, accessed 2026-12-06. Verified: read primary.
  2. Intel, "Intel TDX DCAP: Quote Generation Library and Quote Verification Library" (Quoting Library API), 2026-July, App. A.3.1 TD Quote Header, A.3.5–A.3.8, https://download.01.org/intel-sgx/latest/dcap-latest/linux/docs/Intel_TDX_DCAP_Quoting_Library_API.pdf, accessed 2026-12-06. Verified: read primary.
  3. AMD, "SEV Secure Nested Paging Firmware ABI Specification", Publication 56860 Rev 1.60, Nov 2026, §3.7 VLEK, VCEK/CSVCEK section, Appendix B Tables 152–155, https://docs.amd.com/v/u/en-US/56860_PUB_SEV_SNP (PDF via the docs.amd.com API, document NJQrpYY7KZGtlxDEdBGtzA), accessed 2026-12-06. Verified: read primary.
  4. NVIDIA, "Confidential Compute on NVIDIA Hopper H100" whitepaper WP-11459-001 v1.0, "Attesting the GPU" (pp. 22–23), https://images.nvidia.com/aem-dam/en-zz/Solutions/data-center/HCC-Whitepaper-v1.0.pdf, accessed 2026-12-06. Verified: read primary.
  5. DMTF, "Security Protocol and Data Model (SPDM) Specification" DSP0274 Version 1.4.0, Date 2025-05-15, Status Published, ALGORITHMS tables (ML-DSA SigLen, SLH-DSA, ML-KEM-1024), https://www.dmtf.org/sites/default/files/standards/documents/DSP0274_1.4.0.pdf, accessed 2026-12-06. Verified: read primary (header and algorithm tables).
  6. DMTF, "SPDM 1.4 Features Overview" slides, 2025, https://www.dmtf.org/sites/default/files/SPDM_1.4_Features_Overview.pdf, accessed 2026-12-06. Verified: read primary.
  7. CHIPS Alliance, "Adams Bridge spec" (Caliptra 2.0 docs), https://chipsalliance.github.io/caliptra-web/docs/2.0/hardware/adams_bridge_spec.html, accessed 2026-12-06. Verified: read primary (first 100k characters).
  8. Intel Newsroom, M. Ferron-Jones, "Confidential Computing: Growing Momentum, Sharpened Focus" (opinion, undated), https://intel.com/content/www/us/en/newsroom/opinion/confidential-computing-growing-momentum-sharpened-focus.html, accessed 2026-12-06. Verified: read primary.

#### "llmscan" — PRIORITY
- **What it is:**
  - The research meaning is **LLMScan: Causal Scan for LLM Misbehavior Detection** by Mengdi Zhang, Kai Kiat Goh, Peixin Zhang, Jun Sun, Rose Lin Xin and Hongyu Zhang. It is arXiv 2410.16638 (v1 22 Oct 2024; v4 25 May 2025) and appears in **Proceedings of ICML 2025 (PMLR 267)** [1]. Code: github.com/zhangmengling/LLMScan.
  - Unrelated tools with the same name:
    - PurCL/LLMSCAN, a Tree-sitter source-code parser for LLM-based program analysis [2].
    - adityaarakeri/llmscan, a CLI that checks which local LLMs your hardware can run.
    - andrewaeva/llmscan, an LLM-based SAST scanner.
- **Mechanism:** LLMScan "monitors the inner workings of an LLM through the lens of causal inference" by measuring the causal contributions of input tokens and transformer layers [1, abstract]. It runs two kinds of intervention:
  - **Token level:** intervene on each prompt token at the embedding layer, then measure the Euclidean distance between the original attention scores and the post-intervention attention scores.
  - **Layer level:** skip transformer layer ℓ (let the output of layer ℓ−1 bypass it) and take CE = logit₀ − logit₋ℓ for the first output token [1, §3].

  The resulting "causal map" feeds a lightweight trained classifier. Detection happens before the first token is generated.
- **Proves / assumes:**
  - It detects four misbehaviors: untruthful output (lies), toxic output, harmful output from jailbreaks, and harmful output from backdoor attacks. The tests used four LLMs (Llama-2-7b, Llama-2-13b, Llama-3.1 and Mistral) across 13 datasets, "achieving average AUCs above 0.98" [1, §1, Table].
  - It **requires white-box access**: attention scores, the ability to intervene on embeddings and the ability to skip layers. Its detectors are trained per model on labeled normal and misbehavior data.
  - Therefore a **third party cannot run LLMScan on a model it cannot inspect**, such as a remote agent's model behind an API. Only the model operator can run it. This is my inference from the method, which needs internals at inference time.
- **Strongest known attack / failure:** No adaptive-evasion study of LLMScan turned up (looked at arXiv and the paper). The detectors are learned classifiers. By analogy with "The Attacker Moves Second" [prompt-injection item, 9], adaptive attacks that break learned detectors are expected, but nobody has demonstrated one for LLMScan.
- **SRN should take / avoid:**
  - **Avoid** making llmscan, or any model-internals monitor, a network-level trust or verification mechanism. Remote peers cannot run it, and an operator's self-reported scan result is just an unverifiable claim.
  - At most, offer it as an operator-side local safety option for nodes running open-weight models.
- **Sources:**
  1. M. Zhang, K.K. Goh, P. Zhang, J. Sun, R.L. Xin, H. Zhang, "LLMScan: Causal Scan for LLM Misbehavior Detection", ICML 2025 (PMLR 267) [venue UNVERIFIED by the Opus spot-check: arXiv page shows no venue]; arXiv:2410.16638v4, abstract, §1, §3 (Definitions of token- and layer-level causal effect), results table, https://arxiv.org/abs/2410.16638, accessed 2026-12-06. Verified: read primary.
  2. GitHub repository search for "llmscan"; PurCL/LLMSCAN README, https://github.com/PurCL/LLMSCAN; https://github.com/adityaarakeri/llmscan; https://github.com/zhangmengling/LLMScan (created 2024-08-28), accessed 2026-12-06. Verified: read primary (README and descriptions).

#### Prompt injection between agents, and defences
- **What it is:** Instructions hidden in data, such as a web page, an email, a tool output or another agent's message, that hijack an LLM agent.
- **Mechanism / key works:**
  - **Perez & Ribeiro, "Ignore Previous Prompt: Attack Techniques For Language Models"** (NeurIPS 2022 ML Safety Workshop, arXiv 2211.09527). PromptInject framework; studies goal hijacking and prompt leaking on GPT-3 [1].
  - **Greshake, Abdelnabi, Mishra, Endres, Holz, Fritz, "Not What You've Signed Up For..."** (Proceedings of the 16th ACM Workshop on AI and Security, AISec 2023, pp. 79–90; arXiv 2302.12173). Introduces *indirect* prompt injection: adversaries "remotely (without a direct interface) exploit LLM-integrated applications", because these apps "blur the line between data and instructions" [2].
  - **Lee & Tiwari, "Prompt Infection: LLM-to-LLM Prompt Injection within Multi-Agent Systems"** (arXiv 2410.07283, Oct 2024). Malicious prompts "self-replicate across interconnected agents, behaving much like a computer virus". The proposed "LLM Tagging" defence works only "when combined with existing safeguards" [3]. I found no peer-reviewed venue on arXiv.
  - **AgentDojo** (Debenedetti, Zhang, Balunović, Beurer-Kellner, Fischer, Tramèr; arXiv 2406.13352). 97 tasks and 629 security test cases [4].
  - **StruQ** (Chen, Piet, Sitawarin, Wagner; USENIX Security 2025) separates prompt and data into two channels and fine-tunes the model on that format [5].
  - **SecAlign** (Chen et al.; ACM CCS 2025) uses preference optimization [6].
  - **CaMeL, "Defeating Prompt Injections by Design"** (Debenedetti, Shumailov, ..., Carlini, ..., Tramèr; Google/DeepMind/ETH; arXiv 2503.18813). The architecture extracts control and data flow from the trusted query, "so the untrusted data retrieved by the LLM can never impact the program flow". Capabilities and policies are enforced at tool calls. It solves "77% of tasks with provable security (compared to 84% with an undefended system) in AgentDojo" [7].
  - **Beurer-Kellner et al., "Design Patterns for Securing LLM Agents against Prompt Injections"** (arXiv 2506.08837, 2025) gives six patterns: action-selector, plan-then-execute, LLM map-reduce, dual LLM, code-then-execute and context-minimization. Key statement: "As long as both agents and their defenses rely on the current class of language models, we believe it is unlikely that general-purpose agents can provide meaningful and reliable safety guarantees" [8, §2–3].
  - **Willison, "The Dual LLM pattern..."** (blog, 25 April 2023): a Privileged LLM with tools that is "never exposed to" untrusted content, a Quarantined LLM that reads untrusted content but has no tools, and a non-LLM Controller passing opaque variables between them [10].
- **Proves / assumes:**
  - Model-level defences (StruQ, SecAlign, detectors, tagging) are empirical.
  - Architectural defences (CaMeL, the design patterns, dual LLM) give guarantees only for the privileged control flow, and they assume the trusted query and the policy code are correct.
- **Strongest known attack / failure:** Nasr, Carlini, Sitawarin, Schulhoff et al., "The Attacker Moves Second" (arXiv 2510.09023, 2025). Adaptive attacks using gradient descent, RL, random search and human red-teaming "bypass 12 recent defenses ... with attack success rate above 90% for most; importantly, the majority of defenses originally reported near-zero attack success rates" [9].
- **Consensus (sourced):**
  - No known model-level defence is complete; [8] and [9] are the strongest statements of this.
  - The recommended approach is architectural isolation: deterministic code, not the LLM, decides privileged actions, and untrusted data cannot alter control flow ([7], [8], [10]).
  - This directly supports SRN's rule "the LLM never sets payment amounts". Payment amounts, recipients and limits should come from code and user-signed policy, in the style of AP2 mandates or CaMeL capabilities, never from model output that has seen peer data.
- **SRN should take / avoid:**
  - Treat every message from another agent as untrusted data (Prompt Infection [3]).
  - Enforce payment, channel-open and claim limits in non-LLM code using a CaMeL-style policy and capability layer [7].
  - Do not rely on model-side "injection detectors" or alignment tuning as a security boundary [9].
- **Sources:**
  1. F. Perez, I. Ribeiro, "Ignore Previous Prompt: Attack Techniques For Language Models", NeurIPS 2022 ML Safety Workshop, arXiv:2211.09527, abstract, https://arxiv.org/abs/2211.09527, accessed 2026-12-06. Verified: read abstract only.
  2. K. Greshake, S. Abdelnabi, S. Mishra, C. Endres, T. Holz, M. Fritz, "Not What You've Signed Up For: Compromising Real-World LLM-Integrated Applications with Indirect Prompt Injection", AISec '23 (Proc. 16th ACM Workshop on AI and Security), pp. 79–90, DOI 10.1145/3605764.3623985; arXiv:2302.12173, abstract, https://arxiv.org/abs/2302.12173, accessed 2026-12-06. Verified: read abstract only (venue via Crossref).
  3. D. Lee, M. Tiwari, "Prompt Infection: LLM-to-LLM Prompt Injection within Multi-Agent Systems", arXiv:2410.07283, 2024, abstract, https://arxiv.org/abs/2410.07283, accessed 2026-12-06. Verified: read abstract only.
  4. E. Debenedetti, J. Zhang, M. Balunović, L. Beurer-Kellner, M. Fischer, F. Tramèr, "AgentDojo: A Dynamic Environment to Evaluate Prompt Injection Attacks and Defenses for LLM Agents", arXiv:2406.13352, abstract, https://arxiv.org/abs/2406.13352, accessed 2026-12-06. Verified: read abstract only. The NeurIPS 2024 Datasets & Benchmarks venue is UNVERIFIED.
  5. S. Chen, J. Piet, C. Sitawarin, D. Wagner, "StruQ: Defending Against Prompt Injection with Structured Queries", USENIX Security 2025 (per arXiv comment), arXiv:2402.06363, https://arxiv.org/abs/2402.06363, accessed 2026-12-06. Verified: read abstract only.
  6. S. Chen, A. Zharmagambetov, S. Mahloujifar, K. Chaudhuri, D. Wagner, C. Guo, "SecAlign: Defending Against Prompt Injection with Preference Optimization", ACM CCS 2025 (per arXiv comment), arXiv:2410.05451, https://arxiv.org/abs/2410.05451, accessed 2026-12-06. Verified: read abstract only.
  7. E. Debenedetti, I. Shumailov, T. Fan, J. Hayes, N. Carlini, D. Fabian, C. Kern, C. Shi, A. Terzis, F. Tramèr, "Defeating Prompt Injections by Design" (CaMeL), arXiv:2503.18813, 2025, abstract, https://arxiv.org/abs/2503.18813, accessed 2026-12-06. Verified: read abstract only.
  8. L. Beurer-Kellner, B. Buesser, A.-M. Creţu, E. Debenedetti, D. Dobos, D. Fabian, M. Fischer, D. Froelicher, K. Grosse, D. Naeff, E. Ozoani, A. Paverd, F. Tramèr, V. Volhejn, "Design Patterns for Securing LLM Agents against Prompt Injections", arXiv:2506.08837, 2025, §2 (quote, p. 3–4) and §3.1 (six patterns), https://arxiv.org/abs/2506.08837, accessed 2026-12-06. Verified: read primary.
  9. M. Nasr, N. Carlini, C. Sitawarin, S.V. Schulhoff, et al., "The Attacker Moves Second: Stronger Adaptive Attacks Bypass Defenses Against LLM Jailbreaks and Prompt Injections", arXiv:2510.09023, 2025, abstract, https://arxiv.org/abs/2510.09023, accessed 2026-12-06. Verified: read abstract only.
  10. S. Willison, "The Dual LLM pattern for building AI assistants that can resist prompt injection", blog, 25 April 2023, https://simonwillison.net/2023/Apr/25/dual-llm-pattern/, accessed 2026-12-06. Verified: secondary (read primary blog text).

### Not found / unverified
- **NVIDIA H100 Attestation Key algorithm:** the whitepaper gives the identity key as ECC-384 but does not state the AK or SPDM evidence-signature algorithm for H100. A search snippet of NVIDIA's networking SPDM doc lists ECC_NIST_P384 for NIC/DPU devices. "H100 evidence signed with ECDSA P-384" is plausible but UNVERIFIED.
- **TDX attestation depends on an SGX-based TD Quoting Enclave:** seen only in search snippets of Intel enabling guides and FOSDEM slides. UNVERIFIED in a primary source.
- **Intel/AMD/NVIDIA named ML-DSA attestation plans:** none found. Intel says only "post-quantum cryptography and enhanced attestation" for TDX, with no algorithm and no date. Found nothing from AMD or NVIDIA.
- **Caliptra 2.0 using ML-DSA-87 for attestation (not just a PCR_SIGN flow):** only from the Thales brief (secondary, search snippet). The Caliptra version in which ML-DSA landed (2.0 vs 2.1) is inconsistent between sources.
- **Side-channel on Adams Bridge (ePrint 2025/009, "10,000 power traces"):** search snippet only, UNVERIFIED.
- **Mastercard Agent Pay crypto details:** secondary search summary only (Web Bot Auth / RFC 9421 / Ed25519 via Cloudflare).
- **AgentDojo at NeurIPS 2024 D&B and CaMeL's venue:** not confirmed; the arXiv pages show no venue.
- **IETF JOSE/COSE ML-DSA `alg` identifiers,** which an ML-DSA-signed A2A card would need: not checked in this session.
- **did:key spec status:** I read v0.9 at w3c-ccg.github.io. Whether a W3C DID Methods WG version exists with PQ key types was not found (w3.org/TR/did-key and w3c.github.io/did-key both returned 404).
- **x402 governance (any foundation hand-off):** not checked; the spec is cited from the coinbase/x402 repo.

### Top claims for SRN
1. Eclipse attacks are cheap when node IDs are free keys. Ethereum was eclipsed with "only two hosts, each with a single IP address", because node IDs were ECDSA keys generated "in seconds"; ML-DSA keys are no different. SRN needs costly IDs (S/Kademlia static plus dynamic puzzles), per-IP limits, and Bitcoin's countermeasures (test-before-evict, anchors, feelers). [Eclipse 1, 2; S/Kademlia 1]
2. S/Kademlia's d = 4..8 disjoint-path lookups keep 99% of lookups successful with 20% adversarial nodes in simulation (N = 10000, k = 16). Adopt them for SRN's DHT. [S/Kademlia 1]
3. No agent protocol uses PQ crypto. A2A 1.0 (JWS ES256/RS256 over TLS), MCP 2026-07-28 (OAuth 2.1 over TLS), x402 v2 (EIP-712/EIP-3009 secp256k1, Ed25519), AP2 v0.2 (SD-JWT ES256/P-256), ACP (Ed25519/ES256, TLS 1.3) and Visa TAP (Ed25519) are all classical. SRN's PQ stance is a real differentiator, but interop requires a classical bridge or a new PQ JWS profile. [Agent 1, 4, 5, 6, 7, 8]
4. All shipping TEE attestation is ECDSA: Intel SGX/TDX quotes use P-256 (P-384 "currently not supported"), AMD SEV-SNP reports use P-384 only (ABI 1.60, Nov 2026), and NVIDIA H100 identity uses ECC-384. PQ device attestation exists only in SPDM 1.4 (2025-05-15) and Caliptra's ML-DSA-87. SRN cannot use TEE attestation without breaking its no-ECC rule. [TEE 1, 2, 3, 4, 5, 7]
5. LLMScan (ICML 2025) is a white-box causal-intervention detector, with AUC above 0.98 on four open models. It needs model internals, so a remote peer cannot run it on another node's model, and it is unusable as a network-level check. [llmscan 1]
6. Prompt-injection consensus: adaptive attacks beat 12 model-level defences at over 90% success, and the recommended fix is architectural (CaMeL, design patterns, dual LLM). This supports SRN's "the LLM never sets payment amounts", enforced in code and user-signed policy. [PI 7, 8, 9]

---

## 8. Where the prior art pushes on the brief

These follow from the sections above. Items marked *analysis* are the research passes' reasoning, not sourced results. Each needs a proof, a model check or a test before it goes into the spec.

| Brief § | Issue | Basis |
|---|---|---|
| §7 | Δ_safe bounds the reorg depth that flips a confirmed claim into a refund. It gives Q no time to re-submit. Add a payee-side submit deadline, e.g. `T_expiry − Δ_safe − (2R+G+S)`, with S ≥ 12 per BOLT 2, and tie A3's W_claim to it. | *analysis* built on BOLT 2 "cltv_expiry_delta Selection" (§3 [5]) |
| §7 | Make "claim only by Q" (Q's signature, or payout fixed to Q) a consensus rule. P knows every preimage and could close first with a 0-unit claim. | front-running pattern, Pass–shelat §2.3, Orchid §5.10.1 (§3 [17], [11]); EthWord's `msg.sender == channelRecipient` (§3 [21]) |
| §7 | T_expiry is public, so deadlines can be clustered and the chain congested (Flood & Loot), or Q's chain view delayed (time-dilation). Consider jittered expiries, a timestop-style extension during full blocks, a fee-bump path for claims, and delegated claim submission with payout fixed to Q. | Poon–Dryja §3.3.1, §9.2; Harris–Zohar; Riard–Naumenko; Raiden (§3 [4], [6], [7], [10]) |
| §7 | Dust channels: if the claim fee exceeds the channel's value, Q never claims and P gets up to Wc of service free. Set a minimum D, or a fee-aware acceptance rule at Q. State Wc in value, as ILP's bilateral trust limit. | *analysis*; ILPv4 (§3 [12]) |
| §8 | α < b must hold over a single entity's **total capture** from one settlement: payee share, plus miner tips and any coinbase share for the block holding its own claim, plus any side benefit of volume. In Pocket, an entity holding every role recovers about 0.931 of what it burned. | Pocket tokenomics (§4B [20]); *analysis* (§4A) |
| §8 | Keep settled volume out of relay selection, reputation and DHT rank. Otherwise self-dealing buys influence at (b−α)·X. Tor relays inflated their selection weight 89x–177x. | FlashFlow related-work (§4A [5]); Helium HIP-51 second-order rewards (§4B [5]) |
| §8 | Issuance and burn should be in the same unit at the same height, with no price oracle between them. Helium needed a 7-epoch burn average and accepts a 1–2 week lag. | HIP-149 (§4B [9]) |
| §8–9 | With α < b, relays earn less than users spend, so issuance cannot bootstrap relays before demand exists. If a subsidy is wanted, Nym's model (stake × performance on indistinguishable probe traffic, no volume term) is the tested template. It costs a measurer. | Nym docs and papers (§4A [1]–[3]) |
| §8 | Do not present delivery receipts or relay proofs as evidence of genuine demand. Relay Mining and PoRep prove volume or space, not that a real customer exists. | Relay Mining; FIP-0118 (§4B [18], [28]) |
| §8 | Chung & Shi: with a finite block, no non-trivial fee mechanism is both UIC and 1-SCP. Paying relays α·X out of user-driven value is a bounded leak, not a guarantee. | §6 [5] |
| §9 | Do not claim net deflation. With low usage the tail ε·S sets net inflation (Ethereum after Dencun). Never re-mint burned coin (Helium HIP-20 style), because a self-dealer could capture it. | §6 [14], [17], [18] |
| §6 | Drop "Grover-immune" wording. State the PoW claim as a √A query speedup, with each quantum query holding about N bits of graph state coherently, and put work into graph size N rather than the attempt count A. | §5 [2], [3], [10]; *SRN analysis* §5.6 |
| §6 | Replacing siphash with AES-256-CTR changes the hash-to-memory balance Tromp tuned. Re-measure lean and mean miners and trimming cost. Use "half an order of magnitude" as the memory-hardness margin, not "≥10×". | §5 [9], [10] |
| §6 / A2 | Use 1/4–1/3 (falling toward 0 with delay) as the selfish-mining margin, not 1/2. Consider Sattath's timestamp-aware tie-break. Pick confirmation depths from Grunspan–Pérez-Marco P(z) = I_{4pq}(z, 1/2), not Nakamoto's table. Redo the selfish-mining MDP for SRN's reward schedule (tail plus burn). | §5 [6], [25], [26], [29] |
| §2 | A full handshake is about 13.7–17.6 KB, so use a stream transport or explicit fragmentation. Use a stateless responder until the initiator proves key possession (Rosenpass "biscuit"). If any party is authenticated implicitly by KEM (KEMTLS/PQNoise style), send no payment message before key confirmation. | §1–2 [S24], [S26], [S28], [S29] |
| §2 | Keep SIGMA's two invariants: MAC your own identity under the session key, and sign the full transcript including ek and ct. | Krawczyk §3.1, §5.2 (§1–2 [S35]) |
| §3 | TEE attestation is ECDSA-only today, which confirms the brief's choice. LLMScan needs model internals, so `scan_reports` are operator self-claims, verifiable by nobody else. Name them as such. | §7 TEE [1]–[4]; llmscan [1] |
| §3 | Identity = key has no rotation or revocation (did:key's weakness). The brief's SessionCert/root split covers session keys; the root itself needs a migration and revocation story. | §7 DID [3] (*analysis*) |
| §4 | Make the node-ID puzzle mandatory, not optional. Add a dynamic puzzle tied to a recent block hash so IDs cannot be precomputed (IPFS: 146 billion pre-generated IDs). Add per-IP and per-/24 limits and Bitcoin's eclipse countermeasures 1–5, and use d = 4–8 disjoint lookups. | §7 eclipse [1]–[3], S/Kademlia [1]; block-hash puzzle is *analysis* |
| §5 | Code, not the LLM, sets amounts and limits. This matches the published consensus (CaMeL, design patterns, adaptive attacks beat 12 model-level defences). Consider AP2-style user-signed spend mandates. | §7 PI [7]–[9]; AP2 [6] |
| §10 | Not checked: whether Go 1.27's `crypto/mlkem` and `crypto/mldsa` pull any forbidden package (crypto/ecdh, crypto/ecdsa, …) into `go list -deps`. Run that check before relying on the stdlib. | not researched |

---

## 9. What we found and what we did not

| Problem SRN must solve | Near-identical solved problem found? | Where | Gap left for SRN |
|---|---|---|---|
| Unidirectional hash-chain payment channel with on-chain escrow | **Yes.** PayWord (1996) for the chain; EthWord (FC 2019) deploys it on Ethereum | §3 [1], [20], [21] | EthWord's close and timeout paths overlap and it has no domain separation. SRN's disjoint windows and `cid` separation fix that. The Δ_safe semantics still need work. |
| Paying relays per byte without trusting them | **Yes, client-pays.** Orchid (lottery tickets), Mysterium (Hermes), Sentinel; ILP's bilateral credit limit | §3 [11]–[13], §4A [4], [14], [17] | None for client-pays. The credit window Wc is ILP's trust limit. |
| Issuance per unit of relay traffic without self-dealing | **Partly.** Pocket Shannon + PIP-41 (mint 0.975 × burn) and Helium HIP-10 (1:1) deploy the rule | §4A [23]–[26], §4B [2], [19]–[24] | No formal proof anywhere. No system combines it with PoW, where the self-dealer can also be the miner. |
| Proving relay traffic is genuine | **No.** Every attempt ended in trusted measurers, human review or permissioning (TorCoin, Fil+, Helium denylist, Pocket Morse) | §4A [13], §4B [8], [22], [23], [28] | Believed impossible under transcript indistinguishability. Unproven. |
| Impossibility of Sybil-proof per-traffic issuance above burn | **No.** Adjacent results only (Babaioff et al., Cheng–Friedman, Seuken–Parkes) | §4A [27]–[29] | SRN's lemma would be new as a formal statement. |
| PQ authenticated key exchange with no CA | **Partly.** PQNoise (proved, KEM-only), KEMTLS, PQ-WireGuard, Rosenpass (ProVerif); IKEv2 + ML-KEM in the RFC Editor queue | §1–2 | No analysed **SIGMA-I with ML-KEM + ML-DSA** and no identity-hiding analysis of a KEM-based SIGMA was found. SRN's ProVerif model is new work. |
| PQ (no-ECC) peer-to-peer stack | **No.** libp2p is ECC-bound; its only PQ proposal is hybrid and keeps classical authentication | §1–2 [S39]–[S45] | SRN must build its own. libp2p is a reference design, not a dependency. |
| Costly node IDs and eclipse resistance in Kademlia | **Yes.** S/Kademlia (puzzles, disjoint paths); Bitcoin's deployed countermeasures | §7 | Adapt to ML-DSA key sizes; tie puzzles to the chain. |
| PoW with a known bound on quantum advantage | **Partly.** Grover/BBBV/Zalka bounds; Momentum's T^{2/3} quantum lower bound; Equihash k-xor (small quantum gain) | §5 [2], [3], [5], [16] | **No quantum analysis of Cuckoo Cycle exists.** OPEN. |
| Useful-work PoW | **Partly.** Ofelimos is the only one with a ledger-security proof | §5 [22] | Relay work as PoW is ruled out: it is adversary-chosen work. |
| Fee burn with a collusion analysis | **Yes.** EIP-1559 + Roughgarden; Chung–Shi impossibility | §6 [1], [3], [5] | Mapping to relay issuance is SRN's own analogy. |
| Constant-percentage tail emission | **Yes.** Solana terminal 1.5%; Cosmos x/mint 7% floor | §6 [12], [13] | Equilibrium analysis with burn and α is SRN's own. |
| PQ agent protocol (discovery, messaging, payment) | **No.** A2A, MCP, x402, AP2, ACP and Visa TAP are all classical | §7 | SRN would be first. Interop needs a classical bridge or a PQ JWS profile. |
| Remote proof of which model weights are running | **No** without a TEE, and every shipping TEE quote is ECDSA | §7 TEE | PQ device attestation exists only in SPDM 1.4 and Caliptra ML-DSA-87, not in shipping CPU quote formats. |
| Third-party misbehaviour scan of a remote model | **No.** LLMScan is white-box | §7 llmscan | Operator self-claims only. |
| Prompt-injection containment between agents | **Partly.** Architectural defences (CaMeL, dual LLM, design patterns); no complete model-level defence | §7 PI | SRN's "code sets payments" rule matches the consensus. |

---

## 10. The ten claims that matter most to SRN's design

1. **Burn ≥ mint per unit of usage is the only permissionless fix for self-dealt usage rewards found, and Pocket Network already runs it.** Pocket's docs: "For every 100 POKT burned when applications consume data, only 97.5 POKT is minted back as rewards (the current mint ratio is 0.975)". The Global Mint module's docs describe the attack: an operator "could mint an unbounded number of new tokens for themselves by sending fake traffic". Source: Pocket Network, "PIP-41: Deflationary Mechanics", https://docs.pocket.network/token/pip-41/ (re-checked); poktroll repo, `docusaurus/docs/3_protocol/tokenomics/5_token_logic_modules_global_mint.md`, section "Self Dealing Attack", https://github.com/pokt-network/poktroll. Accessed 2026-12-06.
2. **Usage rewards from a fixed pool get self-dealt at high returns.** Helium HIP-10: "an arbitrageur is incentivized to create artificial traffic through their own Hotspots", and one hotspot "earned approximately $21,000 worth of HNT by purchasing $145 worth of DC". The fix, 1:1 with DC burned, makes arbitrage "at best, a zero-sum activity". Source: @abhay, "HIP 10: Usage-based Data Transfer Rewards", 2020-08-18, Summary and Overview sections, https://github.com/helium/HIP/blob/main/0010-usage-based-data-transfer-rewards.md (re-checked). Accessed 2026-12-06.
3. **No published theorem proves SRN's issuance ≤ burn impossibility.** The closest is Babaioff, Dobzinski, Oren, Zohar, "On Bitcoin and Red Balloons", Thm 3.1, which covers Sybils re-slicing an exogenous fee. Source: arXiv:1111.2626v2, §3 (EC 2012 venue not confirmed), https://arxiv.org/abs/1111.2626. Related: Stannat et al., "Achieving Sybil-Proofness in Distributed Work Systems", AAMAS 2021, §5. Accessed 2026-12-06.
4. **Transcript indistinguishability is an old, stated premise.** TorCoin's authors: client-signed bandwidth tokens "would be vulnerable to colluding groups of clients and relays, however, who can simply sign each other's transfer tokens without actually transferring any bandwidth". Source: Ghosh, Richardson, Ford, Jansen, "A TorPath to TorCoin: Proof-of-Bandwidth Altcoins for Compensating Relays", HotPETs 2014, §2.2, https://dedis.cs.yale.edu/dissent/papers/hotpets14-torpath.pdf. Accessed 2026-12-06.
5. **Public on-chain deadlines get attacked.** Flood & Loot: "attacking only 85 channels simultaneously guarantees the attacker will be able to steal some funds" (model-based). Time-dilation: total channel capacity can be stolen "by keeping a node eclipsed for as little as 2 hours". Sources: Harris & Zohar, "Flood & Loot: A Systemic Attack On The Lightning Network", arXiv:2006.08513v4, Abstract; Riard & Naumenko, "Time-Dilation Attacks on the Lightning Network", arXiv:2006.01418v1, Abstract. Accessed 2026-12-06.
6. **Offline probabilistic payments cannot prevent cross-payee double-spending, only deter it with deposits.** This justifies SRN's per-channel escrow, at the price of capital that grows with the number of payees. Sources: Chiesa, Green, Liu, Miao, Miers, Mishra, "Decentralized Anonymous Micropayments", EUROCRYPT 2017, abstract only (full text blocked); Orchid whitepaper v2.0 (2019) §5.10.2, deterrence bound `n·(V_Ticket − V_txn) < B_Membership − V_txn`. Accessed 2026-12-06.
7. **Grover is optimal, and its parallel version gains only √S.** BBBV: NP cannot be solved relative to a random oracle in time o(2^{n/2}). Zalka: "quantum searching cannot be parallelized better than by assigning different parts of the search space to independent quantum computers". Sources: Bennett, Bernstein, Brassard, Vazirani, "Strengths and Weaknesses of Quantum Computing", SIAM J. Comput. 1997, Abstract (arXiv quant-ph/9701001); Zalka, "Grover's quantum searching algorithm is optimal", arXiv quant-ph/9711070v2, Abstract and §4. Accessed 2026-12-06.
8. **Cuckoo Cycle's quantum resistance is an unsupported claim, and its memory-hardness margin is smaller than first claimed.** README: "Cuckoo Cycle is immune from quantum speedup by Grover's search algorithm" (line 19, no analysis given). On memory-hardness: "closer to half an order of magnitude"; the linear TMTO bounty was "paid out on April 30" (2025). Source: J. Tromp, tromp/cuckoo README.md (re-checked), https://github.com/tromp/cuckoo. Aggarwal et al. only list Cuckoo as a "candidate": "Quantum attacks on Bitcoin, and how to protect against them", Ledger 3 (2018), §IV.A. Accessed 2026-12-06.
9. **Cheap node IDs make DHT eclipse trivial.** Ethereum's discovery was attacked "using only two hosts, each with a single IP address", because the attacker "can trivially create thousands of Ethereum node IDs in seconds". Source: Marcus, Heilman, Goldberg, "Low-Resource Eclipse Attacks on Ethereum's Peer-to-Peer Network", IACR ePrint 2018/236, Abstract and §I. The mitigation pattern: Baumgart & Mies, "S/Kademlia", ICPADS 2007, §4.1 (puzzles) and §7 ("even with 20% of adversarial nodes still 99% of all lookups are successful", simulation). Accessed 2026-12-06.
10. **The no-ECC rule rules out every existing agent protocol, TEE quote and libp2p transport, and NIST is moving the same way.** IR 8547 final, §4: "NIST will deprecate quantum-vulnerable public-key cryptography after 2030 and disallow its use under NIST standards and guidelines after 2035" (re-checked). SGX/TDX quotes use attestation key type "2 (ECDSA-256-with-P-256 curve)"; SEV-SNP's only signing algorithm is "ECDSA P-384 with SHA-384". Sources: NIST IR 8547 (October 2026), §4, https://nvlpubs.nist.gov/nistpubs/ir/2026/NIST.IR.8547.pdf; Intel, "SGX DCAP ECDSA Quote Library API" (Sep 2026), App. A; AMD, "SEV-SNP Firmware ABI Specification" 56860 Rev 1.60 (Nov 2026), App. B Table 152; libp2p noise spec (`Noise_XX_25519_ChaChaPoly_SHA256` "MUST"). Accessed 2026-12-06.

---

## Open items carried forward

- **OPEN (research):** quantum cost of Cuckoo-cycle finding (§5.6); a formal no-arbitrage lemma for issuance vs. burn that includes total capture and side benefits (§4A); an identity-hiding analysis of a KEM-based SIGMA-I (§1–2).
- **UNVERIFIED items** are listed at the end of each section. The ones closest to SRN's design are: the full text of Cheng–Friedman 2005; the DAM paper's deposit formula; Forbes and Blockworks Helium revenue figures; the NVIDIA H100 attestation-key algorithm; the FIP-0118 activation date; and the venues of Flood & Loot and Time-dilation.
- **Not searched within budget:** "Moneta", "XPay", Blur incentive farming, Akash, Polkadot inflation, KyberSlash.


## Opus spot-check of this survey (G1, 2026-12-06)

Eight claims sampled and re-read against the primary source by a separate fetch pass (none of them among the six the survey author re-checked):

| # | claim | verdict |
|---|---|---|
| 1 | Pocket poktroll docs: self-dealer "could mint an unbounded number of new tokens for themselves by sending fake traffic" | SUPPORTED (exact text) |
| 2 | Monero tail emission 0.6 XMR/block | SUPPORTED (derived: FINAL_SUBSIDY_PER_MINUTE = 3e11 piconero, 120 s blocks) |
| 3 | Aggarwal et al. abstract: PoW "relatively resistant…"; elliptic-curve signatures broken "as early as 2027" | SUPPORTED (abstract says "elliptic curve signature scheme" and "by the most optimistic estimates") |
| 4 | Tromp README: "Unlike Hashcash, Cuckoo Cycle is immune from quantum speedup by Grover's search algorithm." | SUPPORTED (exact text) |
| 5 | EIP-1559 BASE_FEE_MAX_CHANGE_DENOMINATOR = 8, ELASTICITY_MULTIPLIER = 2 | SUPPORTED (12.5 % is derived, not stated) |
| 6 | LLMScan analyses token- and layer-level causal effects (needs internals); ICML 2025 | mechanism SUPPORTED; venue UNVERIFIED (marked above) |
| 7 | Eyal–Sirer: threshold 1/4 at γ = ½ | SUPPORTED in substance: abstract's "less than 1/4" is the bound under the uniform tie-break fix (γ = ½); the formula (1−γ)/(3−2γ) was also recomputed in sim/check_a2.py |
| 8 | W3C DIDs v1.1 Candidate Recommendation Snapshot 05 March 2026 | SUPPORTED (exact text) |

Result: 0 of 8 refuted; 2 needed qualification, now recorded.
