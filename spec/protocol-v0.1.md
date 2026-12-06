# SRN protocol v0.1 (machine internet)

SRN, the Split Relay Network, is an agent-native peer-to-peer network with post-quantum identity, transport, payments and consensus. This document specifies v0.1 as implemented in `prototype/` and states the status of every claim.

**Labels.** **PROVED**: a written proof checked by Opus, or a mechanized proof (ProVerif, or TLC exhaustive within stated bounds). **TESTED**: code exercises the claim and passes; nothing beyond those cases. **ASSUMED**: a stated assumption, with its source. **BROKEN**: a concrete attack exists. **OPEN**: neither.

**Evidence keys.** `A1`/`A2`/`A3` are the Astra analyses (astra/), each Opus-checked in astra/CHECKS.md. `PV` is formal/proverif/RESULTS.md. `TLA` is formal/tla/RESULTS.md. `T:Name` is a Go test in prototype/. `SIM` is sim/. `S§n` is survey/prior-art.md.

Companion documents: spec/economics.md (issuance, burn, proof of relay), spec/security.md (threats, attacks).

---

## 0. Conventions

- **Encoding.** Every signed or hashed object uses one injective encoding: `E(f1,…,fn) = len(f1)‖f1‖…‖len(fn)‖fn`, with each `len` a 4-byte big-endian length. Integers are fixed-width big-endian. Every hash, KDF, signature and MAC input starts with a distinct ASCII domain label (`"SRN-Tx-v1"`, `"SRN-HC"`, …). Decoders reject a wrong field count, truncation and trailing bytes. `pqc.Encode/Decode`. TESTED.
- **H(label, …)** = SHA3-256(E(label, …)). **KDF(label, key, n, info…)** = first n bytes of SHAKE256(E("SRN-KDF", label, key, info…)).
  - The KDF is a key-prefix SHAKE256 PRF. FIPS 203's implicit-rejection function J also uses SHAKE256 this way.
  - A3 proposes KMAC256 (SP 800-185) for v0.2. Go's standard library lacks KMAC; adding it is a decision for the owner (REPORT §7).
  - Status: ASSUMED (SHAKE256 is a PRF when keyed by prefix).
- **Times.** Block timestamps are Unix milliseconds. Certificate validity is in Unix seconds.

## 1. Cryptographic suite and agility

| id | name | primitives | use |
|---|---|---|---|
| 0x0101 | SIG-SESSION | ML-DSA-65 (FIPS 204) | session keys: handshake, receipts, cards, logs |
| 0x0201 | SIG-HYB-1 | ML-DSA-65 AND SLH-DSA-SHAKE-128s (FIPS 205) | accounts (coins), channel checkpoints |
| 0x0202 | SIG-HYB-ROOT | ML-DSA-87 AND SLH-DSA-SHAKE-256s | root identities, operators |
| 0x0203 | SIG-HYB-FAST | ML-DSA-65 AND SLH-DSA-SHAKE-128f | tests only (fast signing) |
| 0x0301 | KEM-1 | ML-KEM-1024 (FIPS 203) | transport key exchange |
| 0x0401 | AEAD-1 | AES-256-GCM | transport records, handshake identity boxes |
| 0x0501 | H-1 | SHA3-256 / SHAKE256 (FIPS 202) | hashing, KDF, PoW key derivation |

Implementation: Go 1.27 standard library (`crypto/mldsa`, `crypto/mlkem`, `crypto/sha3`, `crypto/aes`, `crypto/cipher`, `crypto/hmac`), plus Cloudflare CIRCL v1.6.3 for SLH-DSA. The binary links none of `crypto/tls`, `crypto/x509`, `crypto/rsa`, `crypto/ecdsa`, `crypto/ed25519`, `crypto/ecdh`, `crypto/elliptic`, `crypto/dsa` or `net/http`; `run_demo.sh` checks this on every run. TESTED.

**Measured sizes and times** (reference machine, one core; `T:TestSignVerifyAllSuites`):

| suite | public key | signature | sign | verify |
|---|---|---|---|---|
| SIG-SESSION | 1,952 B | 3,309 B | 1.1 ms | 0.13 ms |
| SIG-HYB-1 | 1,992 B | 11,173 B | 826 ms | 1.0 ms |
| SIG-HYB-ROOT | 2,664 B | 34,427 B | 1.21 s | 2.0 ms |

**Hybrid AND composition.**
- Both halves sign `E("SRN-HYB", suite, m)`, each under the FIPS context `"SRN/<suite>"`. A signature is valid only if both halves verify under the expected suite.
- EUF-CMA holds if either component is EUF-CMA, with a tight reduction: PROVED (A3 §1).
- Stripping a half, or reusing a signature across suites, is rejected: TESTED (`T:TestHybridStrippingAndCrossSuite`).
- Strong unforgeability (SUF) is NOT claimed. Two signatures whose halves both differ can be recombined (A3 §1, FALSE row). SRN signs the SLH-DSA half deterministically, so recombining honest signatures only reproduces an existing one (`T:TestHybridRecombinationOfHonestSignatures`). No consensus rule keys on signature bytes: transaction IDs exclude the witness.

**Agility and migration.**
- Every key, signature and address carries a suite ID, and every verifier holds a policy `{accepted, forbidden_from(height)}`.
- Consensus may only stop accepting a suite at a pre-announced height H. Owners migrate by signing a transfer to an address of a new suite.
- A migration included and confirmed d deep before H survives retirement. Broadcasting at tip H−1 is not enough. Both statements: PROVED (A3 Theorem M, with the counterexample). `T:TestAttackDeprecatedSuiteRejected`.
- **Emergency, ML-DSA broken:** hybrid accounts and roots stay safe, because a forgery must also forge SLH-DSA (PROVED, A3 §5). ML-DSA-only session keys become forgeable: switch sessions to an SLH-DSA-SHAKE-128f profile certified under the surviving roots. That profile needs its own agreement proof (OPEN).
- **Emergency, SLH-DSA broken:** symmetric to the above; ML-DSA protects the hybrid accounts and roots.
- **Emergency, SHA-3/SHAKE broken:** depends on the break.
  - A collision breaks digest binding.
  - A chained-preimage break breaks payments.
  - A family-wide SHAKE break also undermines ML-KEM, ML-DSA and SLH-DSA internals.
  - SRN has no third standardized assumption family with acceptable sizes. OPEN.

## 2. Identity

| object | signed by | fields | check |
|---|---|---|---|
| Root | — | SIG-HYB-ROOT keypair; `id = H("SRN-ID", suite, pub)` | — |
| SessionCert | root | root suite+pub, ML-DSA-65 session pub, not_before, not_after, serial | root signature, policy, validity window |
| OperatorBinding | operator root | agent id, operator suite+pub, operator name, descriptor hash, validity | operator signature; agent id matches |
| ModelAttestation | operator root (+ scanners) | agent id, model family, model id, weights digest or `provider:<ref>`, runtime, scan reports | operator = bound operator; every scan report signed by its scanner |
| AgentCard | session key | cert, binding, attestation, role, capabilities (with JSON schemas, prices), endpoint, pay address, price per KiB, seq, expiry | full chain above; agents must carry binding + attestation |

- **Keys come from seeds.** Every key derives deterministically from a 32-byte seed through SHAKE256 (`pqc.NewSigner`); wallet backup is that seed.
  - In the demo, node seeds derive from node names. This is testnet-only, so that genesis allocations and bootstrap IDs can be computed in advance.
- **Model attestation is an accountable claim, not a proof** (ASSUMED-by-accountability).
  - Remote proof of which weights are running needs a hardware root of trust. Every shipping TEE attestation chain (SGX/TDX ECDSA P-256, SEV-SNP P-384, H100 ECC-384) uses classical ECC, which the brief forbids (S§7).
  - LLMScan (ICML 2025) is a white-box causal scan that needs model internals, so a remote peer cannot run it (S§7).
  - SRN therefore provides a signed scan-report hook. In the demo the scanner signs `not_run:hosted_model_no_weight_access` instead of claiming a pass.

## 3. Transport (no TLS, no CAs)

**Framing.** Every connection carries `u32be(len) ‖ payload` frames. The first frame starts with the magic `"SRN/0.1\0"`, and a responder rejects any other first frame (`T:TestBadMagic`). Handshake frames are limited to 1 MiB, record frames to 64 KiB.

**Handshake** (SIGMA-I with a KEM; `transport.Client`/`Server`):

```
M1  I→R: magic ‖ E("M1", suite_list, ek_I, n_I)         ek_I: fresh ML-KEM-1024 key; n_I: 32 random bytes
     R:  (ss, ct) ← Encaps(ek_I); n_R random; T ← chain(M1, ct, n_R)
         (encR, encI, finR, finI) ← KDF("hs", ss, 128, T)
M2  R→I: E("M2", ct, n_R, AEAD_encR[ad=T](E(cert_R, σ_R, mac_R)))
         σ_R = Sig_R("hs-resp", T‖cert_R);  mac_R = HMAC-SHA3(finR, T‖…‖σ_R)
     I:  dk_I decapsulates ct; verify cert_R, the pinned identity, σ_R, mac_R; then erase dk_I
M3  I→R: E("M3", AEAD_encI[ad=T'](E(cert_I, σ_I, mac_I)))   σ_I, mac_I over the running transcript
keys: (k_I→R, k_R→I) ← KDF("traffic", ss, 64, T_final);  session id = H("SRN-SID", T_final)
```

The running transcript `T` is a SHA3 chain over every handshake field in order. Both signatures cover everything before them, including the suite list.

- **Pinning.** The initiator must know the responder's root identity before dialing, taken from the DHT card or a bootstrap list. Unless `AllowUnpinned` is set (tests only), it refuses to proceed and never releases its own identity to an unauthenticated responder. This rule came from A3 §2 and is now enforced.
- **Records.** AES-256-GCM, one key per direction, 96-bit nonce = `0^32 ‖ counter`, associated data = direction byte ‖ counter. The key ratchets every 2^20 records (`KDF("rekey", k)`). Any tampering, reordering, replay or truncation fails authentication (`T:TestRecordReplayAndReorderRejected`).
- **Results.**
  - PROVED symbolically, unbounded sessions (PV):
    - session-key secrecy, including forward secrecy after both long-term keys leak;
    - mutual injective agreement, with the initiator agreeing on a transcript that covers M1 and the suite list (downgrade resistance);
    - KCI resistance;
    - initiator identity hiding against an active attacker.
  - PROVED computationally (A3 Theorems A, K): stage-specific injective agreement and forward-secret key indistinguishability, with bound min{1, 2B + 2G(ε_K + 2ε_F)}.
  - Negative controls fail as expected (PV): no signature check, a static KEM key, and a signature not over the transcript.
  - TESTED: tampering of every handshake message at four offsets, wrong pinned identity, suite downgrade, bad magic.
- **Limits.**
  - Responder identity is hidden only from passive observers. An active initiator learns it, which is inherent (A3).
  - Lost-M3 asymmetry: the initiator may accept while the responder has not. The first application response gives key confirmation (A3).
  - The finished MACs are not needed for authentication (PV `neg_nomac`, A3). They are kept for key confirmation.
  - **Measured cost** (`T:TestAttackHandshakeFloodCost`): 0.6 ms of responder CPU per replayed M1. M2 is 27× the size of M1 with hybrid root certificates, and the amplification goes only to the TCP peer. Never run this handshake over UDP without a stateless retry cookie.
  - **Deltas from A3's recommended v0.2 wire format:** KMAC256 KDF; fixed 64 KiB padding of identity flights, so that different root suites cannot be told apart by length; explicit profile selection. Not yet implemented.

## 4. Discovery

Kademlia-style DHT over SRN sessions (`dht`):
- Node ID = root identity; k = 8 contacts per bucket.
- RPCs: `dht.ping` (exchange cards; the card must belong to the caller), `dht.find_node`, `dht.store`, `dht.find_value`.
- Values are AgentCards stored under `H("SRN-DHT", "cap", name)`, for capability names and for `role:<role>`. A storer accepts a card only if it advertises that key. Within each key it keeps the highest `seq` per author.
- Iterative lookups query the 8 closest known nodes per round, up to 8 rounds, and verify every returned card end to end.
- Bootstrap: dial a seed node whose identity is known in advance (as with hard-coded seeds), ping, look up your own ID, publish.

Security:
- **Integrity holds.** Storers can drop records but cannot forge them. Rewritten endpoints, cards signed by the wrong key and unbound agent cards are all rejected (`T:TestAttackImpersonationViaDiscovery`). TESTED.
- **Availability under eclipse/Sybil attack is OPEN.** Free node IDs let an attacker crowd the keyspace near a target. An S/Kademlia-style node-ID puzzle is implemented (`ident.IDPoWBits` = 16 on the testnet; raise to ≥ 24 for a larger network, see astra/A8-dht-sybil.md); disjoint lookup paths (S§7) are not implemented.

## 5. Messaging

- Inside any SRN session, RPC messages are newline-delimited JSON `{id, op, body, error}`. A handler can take over the session for tunnelling (`netx.Hijack`).
- **Capabilities** carry a JSON schema for params and result. Validation (`agent.Schema`) supports a strict subset of JSON Schema and rejects unknown fields by default.
- **Request:** `{req_id, capability, params, token}`.
- **Response:** `{req_id, result, token_units, response_sig, receipt}`.
  - `response_sig = Sig_B("svc-response", E(H(req), result, units))`.
  - `receipt = Sig_B("delivery-receipt", E(e2e_sid, bytes_received_from_payer, bytes_sent_to_payer))`.
- **Prompt-injection containment:** the model proposes; code disposes.
  - Payment amounts, capability policy and schema checks never read model output.
  - Peer content reaches a model only fenced as untrusted data.
  - Smuggled fields are rejected by the result schema (`T:TestAttackPromptInjectionCannotMovePayments`). TESTED for the payment path.
  - A model's judgement of peer content can still be manipulated. OPEN, as for all LLM systems.

## 5b. srn:// — HTTP over SRN/0.1 (the post-quantum HTTPS)

- **URL:** `srn://<id>[@host:port]/path?query`. `<id>` is the server's root identity: the 32-byte digest of its hybrid ML-DSA-87 + SLH-DSA-256s public keys, written as 52 lowercase base32 characters so it fits a DNS label. There is no DNS lookup and no certificate authority.
- **Resolution:** with a host hint, dial it. Without one, look the identity up in the DHT under `node:<id>`; every node publishes its card there.
- **Session:** the SRN/0.1 handshake, pinned to `<id>`. A server that cannot prove that key is refused (`TestFetchVerifiesIdentityAndServes`). The client sends `web.open`, and the session then carries plain HTTP/1.1.
- **Server modes:** `srn web -dir DIR` serves files, with path traversal confined to the directory (tested). `srn web -upstream HOST:PORT` forwards the stream to an existing web app, the way a TLS terminator does.
- **Browsers:** `srn proxy` on localhost accepts `http://127.0.0.1:8118/<id>/path` (path form) or works as an HTTP proxy for `http://<id>.srn/`. It refuses to start without a per-launch secret in `SRN_BRIDGE_TOKEN` (environment only) unless `-insecure-no-token` is given, and every request must carry it in `Srn-Bridge-Token`; the path form puts all srn sites in one browser origin, so ordinary browsers should use the proxy form or a native client (SRN Browser, the Firefox patches). Everything beyond the local machine is SRN/0.1.
- **No TLS anywhere.** HTTP is parsed with `net/textproto`; `net/http` is never linked, because it pulls in `crypto/tls`.
- **Compared with TLS 1.3:**
  - Stronger: post-quantum key exchange and identities; no certificate authority; a mechanically checked handshake; the client is always authenticated, but hidden from passive observers.
  - Weaker today: an ~88 KB handshake (measured, astra/A8-dos-resumption.md) against ~4 KB; no 0-RTT or session resumption; no HTTP/2 or HTTP/3. Human-readable names: §5c.
- **Status:** TESTED locally (`internal/web`) and across the Internet. Three sites on the public testnet server, one of them an unmodified Python `http.server` fronted by `srn web -upstream`, were fetched by identity from a client and rendered in a browser through the bridge.

### 5b.1 Pages for agents, the site manifest, signed content, search

Code: `internal/web` (`agentpages.go`, `markdown.go`, `manifest.go`, `contentsig.go`), `internal/search`, `srn search`, `srn fetch -md -verify -save-proof`, `srn verify-proof`. Status: TESTED locally over SRN (`TestAgentPagesOverSRN`, `TestUpstreamSigned`, `TestCrawlAndSearchOverSRN`, the review regressions in `agentpages_test.go` and `search/review_test.go`, the name-tier and `.self` rules in `search/tiers_test.go` and `TestCrawlNameResolverTierRule`). The live public servers run builds from before this section and serve HTML only, unsigned.

- **Markdown and plain text for agents.** `srn web -dir` answers an HTML page in three forms.
  - **Which form.** HTML is the default, and what browsers get. `Accept: text/markdown` or `?format=md` gets `text/markdown; charset=utf-8`. `Accept: text/plain` or `?format=txt` gets `text/plain; charset=utf-8`. From `Accept`, Markdown or text is chosen only when it is named explicitly with a q-value above HTML's, or equal to HTML's when HTML is not named. HTML's q is that of its most specific matching range: `text/html`, then `application/xhtml+xml` (only when `text/html` is not named), then `text/*`, then `*/*`. A wildcard never selects Markdown, so browsers keep getting HTML.
  - **Site-supplied forms.** A site may ship its own forms next to the page. `page.md` (or `page.markdown`) wins for Markdown. For text, `page.txt` wins, then `page.md` stripped of Markdown. Otherwise the server converts the HTML.
  - **The converter** is a tolerant stdlib tokenizer. It keeps the title, headings, paragraphs, lists, quotes, code, links resolved to absolute `srn://` URLs, images with alt text and simple tables. It drops scripts, styles, nav, footers, forms and hidden elements. It escapes text that would read as Markdown structure, within each run of text; structure formed across separate elements is not prevented. A directory index reached without its slash (`/docs`) resolves links as `/docs/`.
  - **Headers.** These responses carry `Vary: Accept`. If the HTML page has `<meta name="robots" content="noindex">`, its Markdown and text forms carry `X-Robots-Tag: noindex`. So do its `.md` and `.txt` twin files when fetched directly, if any HTML sibling (`.html` or `.htm`, all lower or all upper case) opts out.
- **Manifest: `GET /.well-known/agent.json`.** The server generates it from the site directory and rebuilds it at most every 10 s:
  ```json
  {"srn_agent": 1, "name": "…", "description": "…", "host": "<52-char host id>",
   "index": false, "max_pages": 20,
   "pages": [{"path": "/", "title": "Home", "markdown": "/?format=md"},
             {"path": "/a.html", "title": "A", "markdown": "/a.md"}],
   "services": [{"name": "wallet.svc", "description": "…", "schemas": ["…"], "caps": ["…"]}]}
  ```
  - **Pages** are the `*.html`, `*.htm`, `*.md` and `*.markdown` files, matched case-insensitively. There are at most 1,000, sorted, and any path segment that starts with a dot is skipped. `markdown` points at the `.md` (or `.markdown`) twin when there is one; otherwise it is the path with `format=md` added to its query.
  - **The site's own file.** A site may put `.well-known/agent.json` in its directory. Its `name`, `description`, `index`, `max_pages` and `services` override the generated values, and a `pages` array replaces the generated list. `host` and `srn_agent` always come from the server. A malformed file is ignored.
  - **Fields for crawlers.** `"index": false` asks search engines not to index the site; `srn search` honours it. `max_pages` can only lower a crawler's per-site budget.
  - **Services** names the SRN-AP / `.svc` endpoints and their schema ids (agent-protocol §1, §6.3; names: `prototype/NAMES-CONTRACT.md` "Agent-readable sites").
  - **Upstream mode:** the manifest is the app's own.
- **Signed content: `Srn-Content-Sig`.** Every response `srn web` sends after reading a request target is signed with the server's ML-DSA-65 session key. That covers files, generated forms, errors, the manifest and app answers.
  - **What is signed:** `pqc.Encode("SRN-Content-v1", host id, request target, status, Content-Type, SHA3-256(body), unix time, H("SRN-Content-Cert", session cert))`, signed with `Session.Sign("web.content", …)`. For a HEAD in directory or app mode, the signature covers the body a GET would send.
  - **Not covered:** other headers, such as `Location`, `Content-Encoding` and `X-Robots-Tag`. A signed redirect does not prove where it pointed.
  - **Not signed at all:** a 400 for an unparsable request and a 502 sent before the request is read, because there is no target to bind.
  - **Header format:** `Srn-Content-Sig: v=1; id=<64 hex>; t=<unix>; h=<64 hex>; c=<64 hex>; s=<base64>`, parsed strictly.
  - **The certificate.** `Srn-Content-Cert: </.well-known/srn-cert>; sha3=<64 hex>` names the session certificate. The server serves it at `/.well-known/srn-cert` (`ident.SessionCert` encoding, root-signed). It is the certificate the handshake presents, so a live client verifies against the certificate it just authenticated (`web.VerifyResponse`, `srn fetch -verify`). `-verify` prints nothing to stdout when the check fails.
  - **Proofs.** `srn fetch -save-proof FILE` stores the target, status, content type, header, body and certificate. `srn verify-proof FILE` checks it offline: the root signed the certificate, the certificate was valid at `t`, and the session key signed exactly these bytes. The session certificate changes when the server restarts, which is why the proof carries its own copy. Freshness is the verifier's call. A proof shows what the server said, not that it is true, and it does not stop the server from signing something else for the next request.
  - **Size and time cost:** the header value is 4,638 bytes with a 10-digit timestamp (3,309-byte signature, base64), and the full line with name and CRLF is 4,657 bytes. `Srn-Content-Cert` adds about 100 bytes, so a response grows by about 4.7 KB. On an reference machine, signing takes about 0.5 ms and verifying about 0.23 ms (`BenchmarkSignContent`, `BenchmarkVerifyContent`, 16 KiB body). The ~40 KB handshake (§5b) is unchanged and paid once per connection.
  - **Upstream mode.** A body that ends within 8 MiB and 2 s is buffered, signed and sent with a Content-Length. That covers a Content-Length body, a chunked one and a close-delimited one. Otherwise it is streamed unsigned, keeping a declared length and re-chunking the rest, so slow streams keep flowing. Such responses are marked `Srn-Content-Unsigned: stream | too-large | head`. Event streams are always streamed. Copies of `Srn-Content-*` headers sent by the app are removed, so only the server signs. A `Content-Type` that the app lists in `Connection` is dropped, and the signature then covers an empty type.
- **Search: `srn search`.** The search engine is ours: an inverted index with BM25 ranking (k1 = 1.2, b = 0.75), title terms weighted 3×, and snippets, saved as `docs.json` in a data directory.
  - **Discovery.** `srn search -crawl` finds sites from four sources:
    1. names in name transactions on the pinned chain node's best chain (`p2p.blocks_after`, which old builds serve too), each resolved by the verifying resolver;
    2. `role:web` DHT cards of servers that no name already covers;
    3. `-names` and `-url`; subnames such as `blog.post` exist only as DHT records and are not listed on chain, and a `-url` page is fetched first, as given (for a site found through a link, the home page comes first);
    4. `srn://` links between sites.
  - **Name tiers (§5c.0).** A legacy name is crawled as before. A tiered name is crawled only when its verified record lists `web.open`: every `.site` record must; an `.agent`, `.box` or `.svc` record only when it says so itself. Mailboxes, paid services and agents that do not claim to serve pages are never dialed. Discovery leaves such names out, and the fetcher refuses them before it dials, however they were found (chain, link, `-names` or `-url`) (`search.WebName`). That refusal is an ordinary failure, not a lapsed name, so it removes nothing.
  - **`.self` is never crawled.** `names.Valid` and `web.ParseURL` refuse every `.self` host before any lookup, so a `.self` seed or link is dropped without a request.
  - **Where it dials.** A link names an identity, never a dial endpoint. Without `-allow-private`, loopback, private and link-local endpoints are refused everywhere the crawler dials an address it did not choose: site endpoints, DHT contacts during lookups, and SPV header sources taken from the DHT. The operator's own `-seed`, `-chain` and `-validator` addresses are trusted as given.
  - **Per site.** The crawler reads `agent.json` first. The site is skipped for this crawl (fail closed) if that fetch gets no answer, is rejected (bad signature, unverified name), returns a 5xx, or returns JSON that does not parse. A 404, or a non-JSON answer from an app that serves every path, means no manifest. It then follows same-site links breadth-first within the page budget, asking for `text/markdown, text/html;q=0.9, text/plain;q=0.8`, and converts HTML itself when an older server ignores that.
  - **Budgets.**
    - Per response: 4 MiB and 1 minute. The response head goes through the same strict reader as every other hop (CRLF line ends only; bare LF, stray CR and obs-fold are rejected), and a server silent for 30 s ends the fetch.
    - Per crawl: 256 MiB and 30 minutes (`-max-bytes`, `-max-time`). Both are checked before every request, manifests included. The byte count covers bodies received, so a crawl can overshoot it by one response (at most 4 MiB). A failed read is not counted; the per-response caps and the failure brake bound it instead. Discovery (the chain walk and name resolution) runs before the crawl clock starts.
    - Per site: it stops after 3 fetches in a row fail to get an answer. Pages over 4 MiB are skipped; they count as an answer.
    - The index is saved every 20 pages (at most once a minute) and at the end.
  - **What is kept.** Every stored page keeps the server id the handshake authenticated. A signed page also keeps its signature and a proof: target, status, body up to 4 MiB, and certificate, with at most 128 MiB of proofs per index. "Signed" is re-earned when the index loads. Only a proof that still verifies, for the result's own path, keeps it, and the result's title and text are then rebuilt from the signed body. Pages from servers that do not sign are kept and marked unsigned.
  - **What is rejected.** A page is rejected if its signature fails or names another server, if it comes from a different server than the site's first page, or, for a name, if that fetch's name binding did not verify.
  - **What is removed.** A page answering 404 or 410 is removed. A name that is no longer active on chain has its results removed; a name whose record is merely not found in the DHT keeps them (the lookup may fail only for now). When a name answers from a new server, results kept under that name from the old server are removed. An opt-out removes the server's results under every name and raw id, and further aliases of that server in the same crawl are skipped. Control characters are stripped from indexed text.
  - **Serving results.** `srn search -serve` serves the results over SRN with `web.Server` in app mode, so they are signed too. `GET /?q=` gives a plain HTML page, `/?q=&format=md` (or `Accept: text/markdown`) gives Markdown, and `/search.json?q=` gives JSON. Each result shows its title, `srn://` link, snippet, verified server key, and whether the page was signed. The search site's own pages say noindex, and its manifest says `"index": false`. The intended name is `search.site`; it is not registered yet.

## 5c. SRN Names (first-tier spaces from `names_tiers_height`; v0.2 from `names_v2_height`; v0.1 before it)

Interface contract (shared with the Firefox and SRN Browser work): `prototype/NAMES-CONTRACT.md`. Code: `internal/names` (syntax, records, resolver), `internal/chain/names.go` (transactions, state), `internal/dht` (`dht.store_name`, `dht.find_name`), `internal/web` (bridge, fetch), `srn name …` (CLI).

### 5c.0 First-tier name spaces (consensus change from `names_tiers_height`)

names get first-tier spaces with dots, `srn://base.agent`; the first tiers are `.agent` and other reserved tiers. Code: `internal/names/tiers.go` (tiers, registrable unit, URN), `internal/names/records.go` (tier fields and checks), `internal/chain/names_v2.go` (registration rule, fee), `internal/chain/state.go` (`names_tiers_height`).

**Tiers.** Four reserved first-tier labels: `agent`, `site`, `box`, `svc` (`names.Tiers`). A fifth reserved suffix, `self`, is browser-internal and never registrable at all (below). No one owns a tier: there is no tier record, no tier key and no tier fee recipient. A tier label is never registrable by itself.

**Registrable unit.** From `names_tiers_height` the only name a `name_reveal` may register is `<label>.<tier>`: exactly two labels, the second one of the four tiers, the first a label under the usual syntax (`[a-z0-9-]{1,63}`, no leading or trailing `-`, no `xn--`, not numeric-looking). Single-label reveals are refused, so a bare tier label (`agent`) can never be registered and a two-label name with an unknown last label (`base.foo`) is refused as well. Subnames under a registered name (`notes.base.agent`, at most 4 labels in all) are records signed under the registered name's delegation, as today. `names.Registrable(name)` returns the unit that owns a name: the last two labels when the last label is a tier (`notes.base.agent` → `base.agent`), else the last label (`notes.alice` → `alice`). It replaces "top-level name" everywhere a name is looked up on chain, delegated or counted (resolver seq floors, delegation `name`, DHT slot owner).

**Per-tier record rules.** A record whose name ends in a tier (the registered name and every subname under it) must be a v0.2 record (it has a `delegation`) and must satisfy its tier's rule. The rules run in `Record.CheckFormat` (shape, cheap) and `Record.Verify` (signatures, after the record signature), and both run at DHT store time (`dht.store_name`), when a DHT reader accepts a record (`dht.find_name`), and in the resolver. Tier fields on a record of another tier or of a legacy name make the record invalid.

| tier | record must carry | checks |
|---|---|---|
| `.agent` | `agent_card`: the target's full signed AgentCard | proves the target is an accountable agent, not that it agreed to this name (neither the card nor the binding names it; legacy names behave the same; an opt-in name list in the card is future work). Role `agent`; the card's certified id = the record's `server_id`; `AgentCard.Verify` at the check time passes (session certificate, card signature, operator binding, model attestation signed by the bound operator, every suite allowed). The record may be up to 320 KiB (`MaxAgentRecordBytes` = a DHT-valid card of up to 256 KiB, `dht.MaxCardBytes`, plus 64 KiB of record around it; a production-suite record is about 190 KB); other records keep 64 KiB. DHT storers cap all stored name records at 256 MiB (`MaxNameStoreBytes`) and resolvers cache at most 64 MiB of records (`MaxCacheBytes`). A cached or re-checked resolution also ends at the card's expiry and the binding's `not_after`. |
| `.site` | `web.open` in `capabilities` | the owner states the target serves srn:// pages; the target proves it when the bridge opens `web.open` (a target that does not answers 502 like any failed handshake) |
| `.box` | `box: {relay_id, mailbox_id, ek}` | `relay_id` a server id in exactly 64 lowercase hex; `mailbox_id` exactly 16 bytes; `ek` exactly 1,568 bytes and a valid ML-KEM-1024 encapsulation key (`mlkem.NewEncapsulationKey1024`) — spec/agent-protocol.md §10 |
| `.svc` | `schemas` (1–16) and `price` | every schema id is 64 lowercase hex (`schema_id = H("SRN-AP-Schema-v1", …)`, spec/agent-protocol.md §6.1); `price = {currency: "srn", fixed, per_chunk, per_kib, max_total}` in base units (1 coin = 10⁸), `max_total ≥ 1`, `fixed ≤ max_total` (§5 pricing) |

The record signature covers the tier fields: when any is present, `E("SRN-NameTier-v1", H("SRN-NameAgentCard", card JSON) or empty, E(relay_id, mailbox_id, ek) or empty, E(currency, fixed, per_chunk, per_kib, max_total) or empty)` is appended to the v0.2 signing bytes. Records without tier fields sign exactly the bytes they signed before. "Card JSON" is Go `encoding/json` of the `ident.AgentCard` struct including `sig`, the same implementation-defined encoding the card's own signature uses today (spec/agent-protocol.md stage 0 replaces both with STB; a non-Go verifier must reproduce Go's output until then).

**Fees.** The v0.2 rent applies to the registrable label: `F(L) × M(tier)` with L the length of `<label>` (so `base.agent` pays the 4-character rent) and `M` the per-tier multiplier (`NameTierFeeMultiplier`: 1 for all four tiers today; a constant so tiers can be priced apart later by a coordinated change). Premium, renewal, grace and release work as in §5c.1 on that rent.

**`.self` (reserved, browser-internal).** `.self` is a fifth reserved suffix for pages a browser answers itself: `srn://settings.self`, `about.self`, `wallet.self`, `keys.self`, `log.self`. It is not a tier anyone can register under and has no URN. `names.Valid` refuses every name whose last label is `self` (`self` alone and `<label>.self` with any number of labels) with `names.ErrSelfReserved` (it wraps `ErrSyntax`), so: (1) no `name_reveal` registers one, under v0.1, under v0.2 below `names_tiers_height` or above it; (2) no DHT node stores a `.self` record (`dht.store_name` runs `Record.CheckFormat`) and no DHT reader accepts one; (3) the resolver refuses a `.self` host with `ErrSelfReserved` before any chain or DHT lookup (not `ErrNotFound`); (4) the bridge answers a `.self` host in path or proxy form with 400 and a text that names the rule, without calling the resolver, `srn fetch` refuses `srn://*.self`, and `srn search` never crawls one (§5b.1). Unlike the four tiers this rule is not gated by `names_tiers_height`: like the reserved top label `srn` it holds at every height on every chain. That is a tightening for chains that could register a single-label `self` before; no known chain holds one (the public names are `post`, `notes`, `app`, `blog.post`, `evidence/names-live`), and a chain that did would no longer replay that reveal. Browsers serve `.self` pages locally and never send a `.self` host to the bridge (NAMES-CONTRACT.md "`.self`"). Tests: `T:TestSelfTierReserved` (syntax, registrable unit, URN, resolver with no lookups), `T:TestSelfTierNeverRegistrable` (v0.1 reveal of `self`; v0.2 reveals of `self`, `home.self`, `settings.self` with tiers at 0 and before activation), `T:TestSelfTierNeverStored` (`dht.store_name` and the reader check), `T:TestBridgeRefusesSelfHosts` (path and proxy forms, any case, resolver never called; `ParseURL`), `T:TestTierRegistrationEntryPoints` (CLI commit and reveal). Removing the `names.Valid` clause makes the registration, DHT and resolver tests fail (a v0.1 chain then registers `self`, and a DHT node stores `self`); removing the bridge check makes the bridge test fail (path form fell through to the bridge help page, proxy form to an empty 400). TESTED.

**Canonical id.** Messages name a tiered name as a URN: `srn:<tier>:<rest>` where `<rest>` is the host without `.<tier>`: `srn:agent:base` ⇄ host `base.agent`, `srn:agent:notes.base` ⇄ `notes.base.agent`. `names.FormatURN` and `names.ParseURN` convert (lowercase only, unknown tier refused, round trip exact). Legacy names have no URN. URLs keep the host form (`srn://base.agent/`).

**Legacy names.** Names registered before `names_tiers_height` (v0.1 or v0.2) keep resolving, renewing and changing policy unchanged; only new single-label registrations are refused. A legacy name spelled like a tier label (`agent`, still registrable on a chain without the height or below it) resolves as itself, but its subnames (`x.agent`) are read as tiered names by every upgraded resolver and DHT node, whatever the chain's height, and never resolve through it (`T:TestTierLegacySuffixPinned`). The reading of a host is chain-independent on purpose: browsers derive the tier from the host alone. The live public chain has no such name, and `srn name commit` refuses a bare tier label client-side.

**Activation.** `Params.names_tiers_height` (JSON, optional; requires `names_v2_height` and must not be below it). Absent means never: the live public testnet keeps its rules and old chains replay with identical roots (`T:TestOldChainsReplayWithFutureActivation` sets the height above their tips). `srn genesis` writes `names_tiers_height` equal to `names_v2_height` when the flag is omitted (so new chains get tiers at 0, and `-names-v2-height -1` still makes a v0.1 chain); `-names-tiers-height -1` leaves it out, and an explicit height below the v2 height or without v2 is refused. The CLI checks a registration's shape against the params before spending a commit: without `names_tiers_height` only single labels, with it at 0 only `<label>.<tier>`, with a later height either (the chain decides by height); bare tier labels are always refused.

**Tests.** `T:TestTierNamesStoreAndResolve` (all four tiers and subnames through DHT store, DHT read and SPV resolve), `T:TestTierRecordRejections` (bad attestation signature, missing attestation, card of another server, non-agent card, oversized card, `.site` without `web.open`, oversized or non-canonical ML-KEM key, short mailbox id, bad or upper-case relay id, missing, non-hash or upper-case schemas, missing or bad price, a record without delegation, delegation by a tier label, tier fields on a legacy name or another tier; each rejected at DHT store and at resolve), `T:TestTierFieldsCoveredByRecordSignature`, `T:TestTierSigningBytesLegacyVector`, `T:TestTierActivationRegistration` (single-label and bare-tier reveals refused after the height, accepted below it; legacy renewal; rent by label), `T:TestTierNamesAndURN`, `T:TestOldChainsReplayWithFutureActivation`, `T:TestTierCredentialLifetime`, `T:TestTierStoreByteBudget`, `T:TestTierStoreIdenticalBeforeVerify`, `T:TestTierResolverCacheByteBudget`, `T:TestTierLegacySuffixPinned`, `T:TestTierPublisher`, `T:TestGenesisTierHeight`, `T:TestTierRegistrationEntryPoints`; `names_demo.sh` end to end. Removing the card check, the ML-KEM parse, the `.svc` schema rule, the post-activation single-label refusal or the label-length rent each makes its test fail. TESTED.

**Browsers.** The bridge contract is unchanged: `Srn-Verified-Name` carries the full host (`base.agent`). A browser derives the tier from the verified host's last label and shows a tier badge (NAMES-CONTRACT.md "Tier badge").

### 5c.1 SRN Names v0.2 (consensus change from `names_v2_height`)

Design: research/names-council.md (Gemini 4 Neon vs GPT-6.2 Astra). Code: `internal/chain/names_v2.go` (rules), `internal/chain/smt.go` (names Merkle tree, proofs), `internal/chain/light.go` (light client), `internal/names/records.go` (v0.2 records, delegation), `internal/agent/names_v2.go` (SPV oracle, wallet ops, publisher).

**What changed from v0.1 (read this first).**
- **The state root changes meaning.** From `names_v2_height` the header's `state_root` is `H("SRN-State-v2", flat_root, names_root)`; `flat_root` is the v0.1 flat hash over accounts, channels, totals, live name commitments and the name-burn counters, and `names_root` is a sparse Merkle tree over all names. Below that height nothing changes (same bytes, same roots).
- **Fees.** Rent is `F(L) = ⌈S₀/10^min(8, L+3)⌉` atoms per term (S₀ = genesis supply), not the v0.1 coin table. Renewal only in the last renew-window of a term. A released name carries a falling premium. All of it is burned.
- **Registration commits to a key policy.** `name_commit` now hides `H("SRN-NameCommit", chain_id, claimant, name, policy_hash, salt256)`; `name_reveal` carries the policy `{K_cur, H(K_r1), H(K_r2)}`, and the claimant must be K_cur's address (the owner account).
- **`name_transfer` and `name_update_key` are gone**, replaced by `name_policy` (2-of-3, the new K_cur must sign) and `name_cancel`; `name_min_seq` is new.
- **Records live 1 hour**, are re-signed every 30 minutes, carry `issued_at`, and are signed by a short-lived record key that K_cur certifies (`delegation`). The v0.1 on-chain record key is dropped: at the fork every v0.1 record stops verifying.
- **The DHT slot of a v0.2 record is keyed by the owner key K_cur**, not by the record key.
- **Resolvers persist** the highest seq per (chain, name, epoch, owner key) across restarts and refuse an equal-seq different record.
- **The bridge proves names (SPV)** when given the chain's params: it verifies a PoW header chain from a checkpoint, requires the pinned node and a separately configured full validator (`-validator`) to report the same current tip, and checks a names proof against that tip. Without params it still trusts the pinned node and says so ("pinned-node" mode).
- **Bridge header contract unchanged**: `Srn-Verified-Name` and `Srn-Verified-Peer` mean what they meant; the conditions behind "verified" are stricter (below), and the bridge re-checks the record's lifetime right before sending the header.

**Activation and hard fork.** `Params.names_v2_height` (JSON, optional). Absent means never: an old params file keeps v0.1 for ever, so the live public testnet (params without the field) stays valid as it is. `srn genesis` writes `names_v2_height: 0` for new chains (`-names-v2-height -1` leaves it out). `T:TestOldChainsReplayWithFutureActivation` replays the public chain (evidence/live-postfix, 2,383 blocks), the earlier live chain (1,403) and the global-demo chain with the height set above their tips: every root identical; with the height set to 1 they fail on the state root, as a hard fork must. `T:TestNamesV2ActivationAndMigration` checks the boundary inside one chain. TESTED.

Hard-fork procedure for a running chain:
1. Pick H at least one day of blocks above the current tip (operators need time) and announce it.
2. Every full-node operator upgrades the binary (v0.1 behaviour is unchanged below H, so upgrading early is safe) and adds `"names_v2_height": H` to the chain's params.json, then restarts. The genesis hash does not change (the field is not in the genesis header).
3. Do not commit names within `commit_max` blocks before H: a v0.1 commitment cannot be revealed under v0.2 (the commitment formula changed) and its fee is lost.
4. At H every v0.1 name is migrated in place: K_cur = the owner account's key, no recovery keys (a *legacy* policy), the v0.1 record key is dropped, `epoch = key_epoch + 1`, `epoch_height = H`. A legacy owner installs a full policy with one owner-signed `name_policy` (no authorizations, the new K_cur signs). Migrated names stop resolving until owners publish v0.2 records, and light clients wait the confirmation depth after H.
5. A node that did not set H forks off at H (its state roots differ); bridges in SPV mode follow the most work.

**Parameters** (named constants in `names_v2.go`; council table at τ = 120 s). `DefaultNameParamsV2(target_spacing)` rescales every wall-clock window to the chain's block time (the commit minimum and the confirmation depth never go below 69 blocks); `Params.names_v2` overrides them (demos, tests).

| parameter | constant | value at τ = 120 s | wall clock |
|---|---|---|---|
| rent per term | `NameFeeV2` | ⌈S₀/10⁴⌉, ⌈S₀/10⁵⌉, ⌈S₀/10⁶⌉, ⌈S₀/10⁷⌉, ⌈S₀/10⁸⌉ atoms for L = 1, 2, 3, 4, ≥ 5 | — |
| term | `NameTermBlocks` | 262,800 | 1 year |
| renew window | `NameRenewWindowBlocks` | last 21,600 blocks of the term; a renewal extends the old expiry | 30 days |
| grace | `NameGraceBlocksV2` | 21,600; owner-only renewal; does not resolve | 30 days |
| prepaid cap  | `NameMaxTermsV2` | expiry ≤ h + 2 terms | 2 years |
| release premium | `NameReleaseBlocks`, `NamePremiumMultiplier` | ⌈100F·(20,160 − d)/20,160⌉ at d blocks after grace, 0 from d = 20,160; burned | 28 days |
| commit-reveal | `NameCommitMinBlocks`, `NameCommitMaxBlocks` | 69 ≤ h_reveal − h_commit ≤ 720 | 2.3 h – 24 h |
| recovery delay | `NameRecoveryDelayBlocks` | 5,040 for any action signed with K_cur | 7 days |
| confirmation (light clients) | `NameConfirmBlocks` | ownership change at `epoch_height ≤ tip − 69` | 2.3 h |
| salt | `NameSaltV2` | exactly 32 bytes | — |

**Transactions (v0.2).**

| type | name_op fields | rule |
|---|---|---|
| `name_commit` | `commit = H("SRN-NameCommit", chain_id, claimant, name, policy_hash, salt256)` | stored at `H("SRN-NameCommitSlot", from, commit)`; a duplicate live slot is rejected |
| `name_reveal` | `name, salt (32 B), policy` | sender = K_cur's address; policy valid (K_cur an allowed hybrid key; two distinct non-zero recovery key ids, neither K_cur's); own slot aged 69–720 blocks; name unregistered or released; burns F(L) plus the premium if a released state exists; owner = sender, expiry = h + term, epoch = old epoch + 1 (1 for a new name), epoch_height = h |
| `name_renew` | `name` | owner only; active (in the renew window) or grace; expiry += term ≤ h + 2 terms; burns F(L) |
| `name_min_seq` | `name, min_seq` | owner only, active; min_seq must rise; records of this epoch need `seq ≥ min_seq` (reset on every epoch change) |
| `name_policy` | `name, action (transfer \| recover), policy, auth[], new_cur_sig` | `auth` = signatures of ≥ 2 distinct policy keys (role 0 = K_cur, 1/2 = recovery keys, whose full keys are revealed and must hash to the committed ids) and `new_cur_sig` by the new K_cur, all over `NameActionDigest = H("SRN-NameAction-v2", chain_id, name, action, epoch, nonce, new_policy_hash, new_owner)`. Both recovery keys signed: executes now (cancels any pending action). Otherwise (a pair with K_cur): pending for 5,040 blocks, one pending action at a time. Transfer needs an active name; recover also works in grace. Executing: policy and owner replaced, epoch + 1, epoch_height = h, min_seq = 0; expiry is inherited. Legacy (migrated) names: an owner tx with no `auth` executes now |
| `name_cancel` | `name, action = cancel, auth[]` | both recovery keys over the digest of the pending policy; clears it. A pending action executes at the start of block `since + 5,040`, so the last cancellable block is `+5,039` |

Every `name_policy` and `name_cancel` increments the per-name action `nonce`; with the epoch in the digest, no authorization replays after an action, a cancellation or a re-registration. `T:TestNamesV2AttackRecoveryTimelockAndCancel`, `T:TestNamesV2AttackTransferWithoutBuyerSignature`, `T:TestNamesV2AttackCommitRevealAndRenewWindows`, `T:TestNamesV2AttackPremiumAndBurnConserveSupply`. TESTED.

**Names Merkle tree and proofs.** 256-level binary sparse Merkle tree over SHA3-256. Path = the bits (most significant first) of `NameTreeKey = H("SRN-NameKey", name)`. Empty subtree = 32 zero bytes at every level; leaf = `H("SRN-SMT-Leaf", key, leaf_bytes)`; inner node = zero if both children are zero, else `H("SRN-SMT-Node", left, right)`. `leaf_bytes = E("SRN-NameLeaf-v2", name, owner, E(cur_suite, cur_pub, r1, r2), expiry, registered, epoch, epoch_height, min_seq, nonce, E(pending action, pending policy, activate_at, since) or empty)`. A proof (`chain.NameProof`, JSON) is `{name, leaf (absent for a proof of absence), flat_root, bitmap (256 bits: which siblings are non-empty), siblings (the non-empty ones, top first)}`; the verifier folds the leaf (or zero) up the 256 levels and checks `H("SRN-State-v2", flat_root, root) = header.state_root`. Size: about 0.3 KB for an absence and 3.3 KB for a leaf with a hybrid K_cur in the prototype tests; at most 256 siblings (8.2 KB) plus the leaf, capped at 32 KiB. The prototype recomputes the tree root from all leaves in blocks that change a name (256 hashes per leaf), which is fine at prototype scale; a production node should keep the inner nodes and rehash one path per changed name. `T:TestNamesV2ProofsAgainstHeader`, `T:TestNamesV2AttackForgedProof` (altered sibling, wrong owner, attacker K_cur, another name's leaf, false absence, dropped sibling, bitmap flip, flat root). TESTED.

RPCs: `chain.name_proof {name, block (zero = tip)} → {header, proof}` (any stored block; it does not assert that the block is the responder's tip); `chain.best_tip {challenge (32 B)} → {challenge, header}` (the node's own current fully validated best tip); `p2p.headers_after {locator, max ≤ 2,000} → [header]`.

**Records (v0.2).** A record with a `delegation` is a v0.2 record: `{…v0.1 fields…, issued_at, delegation, sig}` where `delegation = {chain_id, name (top-level), epoch, key_suite, key_pub (the record key: ML-DSA-65 or hybrid), issued_at, expiry, owner_suite, owner_pub (K_cur), sig}`.
- K_cur signs `E("SRN-NameDelegation-v2", chain_id, name, epoch, key_suite, key_pub, issued_at, expiry, owner_suite, owner_pub)`; the delegation lives at most 30 days (`DelegationMaxLife`).
- The record key signs `E("SRN-NameRecord-v2", …v0.1 fields…, epoch, seq, issued_at, expiry, key_suite, key_pub, H(delegation))`.
- Freshness (`names.FreshAt`, constants in `records.go`): `0 < expiry − issued_at ≤ 3,600 s` (`RecordLifetime`), `issued_at ≤ now + 30 s` (`RecordSkew`; no presigned records) and `now − 30 s < expiry`. So a record a resolver could accept at time t stops being accepted before t + 3,660 s (`StaleBound`). The same window applies to the delegation with 30 days.
- Against the chain: `delegation.owner = K_cur` of the name, `epoch = delegation.epoch = the on-chain epoch`, `seq ≥ min_seq`. A subname record is signed by the top-level name's record key under the same delegation. `next_key` is a hint only: nothing trusts it (`T:TestNamesV2AttackNextKeyIsOnlyAHint`).
- DHT slot: `NameKey(name, KeyID(K_cur))`. Storers check the delegation signature, the record signature and that the slot belongs to the delegation's owner key.
- Publisher: `srn name delegate` (K_cur signs once) writes the record key and its certificate; `srn name publish` signs 1-hour records and re-signs them every 30 minutes (`RecordRefresh`) with a new seq while it runs, and stops when the on-chain epoch leaves the delegation's. K_cur can stay offline between delegations.

**Resolution (v0.2).** The resolver asks the DHT (the iterative lookup queries the K = 8 closest nodes; `names.QueryNodes`) and keeps the highest valid seq. It persists `(seq, digest)` per (chain, name, epoch, owner key) in `<state-dir>/name-seq.json` (written atomically on change) and refuses a lower seq, or a different record with the same seq, even after a restart. Bounds: a resolver that has seen the newer record refuses the older at once; a cold one by 3,660 s; a raised min_seq or an epoch change takes effect as soon as the light client sees it at the tip. A verified resolution is cached for at most 60 s (and never past the record's expiry), which adds up to 60 s to those bounds on a running bridge. `T:TestNamesV2AttackStaleRecordPast3660s`, `T:TestNamesV2AttackLowerSeqAfterRestart`. TESTED.

**Light client (SPV).** `chain.LightClient`, used by `srn proxy`, `srn fetch` and `srn name resolve` when given the chain's params (`-names-params`; `srn name resolve` uses `-params`) and a second full validator (`-validator host:port@<root id>`). Acceptance rule from the A8 audit (`astra/A8-light-client.md`):
1. Checkpoint: the genesis header computed from the local params, plus anchors it trusted earlier (`<state-dir>/headers-<chain>.json`; the header `Confirm` below a verified tip). Only a missing file means first use. A file that cannot be read or decoded, that names another genesis, or whose anchors do not increase in height and work fails closed (`ErrCheckpoint`), and so does a failed write; the bridge never silently restarts from genesis. Checkpoints are final: genesis and the persisted anchors form one trusted sequence, so after a restart every older checkpoint still counts as an ancestor of the tip.
2. Headers from every source (`p2p.headers_after`), each distinct authenticated peer id once (two addresses for one id are one source). Each header gets the full node's checks (`Params.CheckHeader`: chain id, linkage, increasing time within the future limit, ASERT target, Cuckoo cycle, PoW hash). Most work is tracked.
3. **Two required validators.** The operator-pinned node (`-seed`, or `-chain/-chain-id`) and the full validator (`-validator`, a different peer id, run by a separate administrator on a separate network path) must both serve a valid header chain and both name the same current best tip in reply to one fresh 256-bit challenge (`chain.best_tip {challenge} → {challenge, header}`; the reply echoes the challenge over a session authenticated to that id). Extra sources (`-header-source host:port@id`, and up to 6 `role:chain` nodes from the DHT) only add headers: they never vote, and if one shows more work than the agreed tip the bridge refuses.
4. **Observation deadline** (`DefaultObservationDeadline` = 5 s, an availability parameter): from issuing the challenge to the verified answer. On disagreement or a missed deadline the bridge retries with a fresh challenge, at most 3 times (`ObservationAttempts`), then refuses. Two honest validators disagree when a block lands between their replies: about 4 % of lookups at a 5 s gap and 120 s blocks (A8); field measurements are still needed.
5. Fail closed ("SRN: name record not verifiable") when either required validator is missing, down or has the other's id; the two tips differ; the agreed tip is older than 1,800 s (`MaxTipAgeSeconds`); the chainwork-rate check fails or is unavailable; no source returns a proof that verifies against the agreed tip's state root; the deadline passes; or the name's `epoch_height > tip − 69`.
6. Grace and released names are "not found". A pending K_cur-signed action does not block resolution (the current owner still owns the name); it is reported (`pending_change`), and when it executes the epoch changes and the 69-block rule applies.

What the rule gives: if at least one of the two required validators is honest, fully validating and on the canonical chain, an accepted answer is the owner in that validator's current snapshot, even when every optional source is hostile. One dishonest required validator can deny service. An ownership change or reorganization after the observation can still change the owner. The resolver caches a verified resolution for up to 60 s, longer than the 5 s observation lifetime (`LightName.Deadline` carries the bound; the cache in `internal/names` does not use it yet).

The **chainwork-rate rule** (`LightClient.checkRate`) is **defence in depth only**: a failing rate refuses, a passing rate authorizes nothing. Take the newest trusted checkpoint at least 6 hours old (`DefaultRateWindow`, `-rate-window`) on the agreed chain; with E the whole target intervals elapsed since it and W_a the work of one block at its target, require `2 · ΔW ≥ max(0, E − 69) · W_a` in integers (slack `DefaultRateSlack` = 69 intervals). At 120 s blocks that is **55.5 W_a after 6 hours** (E = 180) and 325.5 W_a after 24 hours. This one value replaces the earlier three: the Go code compared against ⌊E/2⌋ − 69 (21 W_a at 6 hours) and the council text said ½ E with no slack (90 W_a). No checkpoint old enough (a chain younger than the window, or no history) makes the check unavailable, and the lookup fails closed. A8 found no support for the council's 2⁻²⁰ daily error target at q = 25 %; the rule's parameters are untested against real hash-rate swings, and if real hash power halves, bridges fail closed.

Tests: `T:TestNamesV2AttackStaleOrSlowHeaderChain` (stale tip, missing validator, a synthetic slow chain), `T:TestNamesV2AttackRoguePinnedNodeLighterFork` (a rogue pinned node's lighter fork is refused, never accepted; a rogue extra source's lighter fork loses on work), `T:TestNamesV2AttackShallowOwnershipChange`, and the A8 regressions in `internal/attacks/light_bridge_test.go`: the exact rate floor at E = 269/270, a missing pinned node or validator, one id at two addresses, no eligible checkpoint, the comparison point after a restart, corrupt/foreign/unwritable checkpoint files, tips one block apart, a heavier extra chain, the deadline at 5 s and 5.001 s; `T:TestA8CheckpointReadError` (`SRN_A8=1`). TESTED. Without params the bridge uses the pinned node's `chain.name` view ("pinned-node" mode, printed by `srn proxy` and `srn fetch -v`): a trust assumption, as in v0.1.

**Not tested / open (v0.2).** The chainwork-rate rule's parameters; the 5 s observation deadline in the field; carrying the observation deadline through the resolver cache; the SPV path against a real eclipse; the hard fork on the live public chain (only replayed offline); proof cost and tree updates at 10⁴–10⁸ names (prototype recomputes the root); DHT record storage growth with hourly records (`security.md` §3: cap records per name per storer, not done); economic effects of S₀-indexed rent (spec/economics.md E5/E6, open for the math agent).

### 5c.2 SRN Names v0.1 (chains without `names_v2_height`, and below it)

**Syntax.** Lowercase labels `[a-z0-9-]{1,63}`, no leading or trailing `-`, joined by `.`; at most 4 labels and 200 characters. A string of exactly 52 base32 characters (a–z, 2–7) with no dot is a raw server id, never a name. The top-level label `srn` is reserved, because `<name>.srn` is the display and proxy-form spelling of `<name>`. Only one-label (top-level) names are registered on chain; subnames (`notes.alice`) exist only as records signed by the top-level owner key.

**Transactions** (fields in `Tx.name_op`; appended to the signing bytes only when present, so every pre-names transaction keeps its bytes, txid and tx root):

| type | name_op fields | rule |
|---|---|---|
| `name_commit` | `commit = H("SRN-NameCommit", chain_id, name, owner, salt)` | stored at slot `H("SRN-NameCommitSlot", from, commit)` with its height; a duplicate live slot is rejected |
| `name_reveal` (register) | `name, salt (16–64 B), key_suite, key_pub` | needs the sender's own slot for `H(chain_id, name, from, salt)`, committed between `commit_min_age` and `commit_max_age` blocks earlier; name valid, top-level, not `srn`, and unregistered or released; burns `fee(name)`; sets owner = from, expiry = h + term, key, `key_epoch = h` |
| `name_renew` | `name` | owner only, active or in grace; expiry += term, at most `max_terms` terms ahead of h; burns `fee(name)` |
| `name_transfer` | `name, new_owner [, key]` | owner only, active; owner = new_owner; the record key is replaced by the given key or cleared; `key_epoch = h` |
| `name_update_key` | `name, key_suite, key_pub` | owner only, active; new record key; `key_epoch = h` (also revokes every earlier record) |

- Record keys must be hybrid suites allowed by the policy (no bare ML-DSA session keys), at most 4,096 bytes, with the two-part hybrid encoding.
- Status at height h: **active** while h < expiry; **grace** while h < expiry + grace (only the owner can renew; the name does not resolve; nobody can register it); **released** afterwards (anyone with an aged commitment can register it, and the old owner loses every right).
- Commit-reveal stops front-running: the commitment binds the owner address, so a reveal seen in the mempool, or a copied commitment, is useless to anyone else, and a commitment made after seeing a reveal is too young until the name is taken. Commitments are keyed by (sender, hash), so a copied hash cannot block the victim's. `T:TestNamesAttackSquattingAndFrontRunning`. TESTED.
- Fees: base fee as for every transaction, plus the name fee burned (`State.BurnedNames`, counted in `Burned`; the conservation audit covers it). Checked with overflow-safe arithmetic.
- State: `names` (owner, expiry, registered height, key suite/pub, key epoch) and live commitments, committed in the state root only when a chain has ever seen a name transaction, so the roots of old chains are unchanged. `T:TestOldChainReplays` replays the 1,403-block live testnet chain and the global-demo chain with every root intact. TESTED.

**Parameters** (`Params.names`; when absent, `DefaultNameParams(blocks_per_year)`). The council (research/names-council.md) replaced these for v0.2 (§5c.1); they stay in force on v0.1 chains:

| parameter | default |
|---|---|
| term | `blocks_per_year` (one year) |
| grace | 90 days of blocks |
| max_terms | 5 |
| commit_min_age / commit_max_age | 3 blocks / 1 day of blocks |
| fee per term (burned) | 100, 100, 20, 5, 1 coins for names of 1, 2, 3, 4, ≥5 characters |

**Records** (`names.Record`, JSON in the DHT):
`{chain_id, name, server_id (64 hex, required), endpoints (≤4 host:port), mailbox?, capabilities? (≤16), schemas? (≤16), next_key_suite?, next_key_pub?, epoch, seq, expiry (unix s), key_suite, key_pub, sig}`.
- `sig` covers `E("SRN-NameRecord-v1", chain_id, name, server_id, E(endpoints…), mailbox, E(capabilities…), E(schemas…), next_key_suite, next_key_pub, epoch, seq, expiry, key_suite, key_pub)`.
- Valid iff: serialized size ≤ 64 KiB; every field within its cap; expiry in the future and at most 30 days (+5 min skew) ahead; signature valid under `key_pub`; and, against the chain, the top-level name is active, `key_suite/key_pub` equal its current record key, `epoch` equals its `key_epoch`, `chain_id` matches. A subname record is signed by the top-level key: that signature is the delegation. `next_key` only announces a planned rotation; the chain decides.
- **DHT slot:** `NameKey = H("SRN-DHT-Name", name, KeyID(key_suite, key_pub))`. A different hash domain from AgentCard keys (`H("SRN-DHT", "cap", …)`), so name records never collide with cap/role/node keys. Because the key id is part of the slot, only the key holder can write it: storers check size, format, slot = NameKey(name, signer) and the signature, keep the highest `seq` per slot, refuse any lower or equal seq, and cap the store at 10,000 records. Storers do not need the chain.
- RPCs: `dht.store_name {Key, Record}`, `dht.find_name {Key} → {record, closer}`; lookups use the same iterative schedule as cards and re-verify every returned record.

**Resolution** (`names.Resolver`): name → top-level label → `chain.name {name, confs}` (the state `confs − 1` blocks below the tip; the client uses k = 3) → NameKey(name, current key) → DHT records → the highest-seq record that passes every check above. The resolver remembers the highest seq accepted per (name, key) and never accepts a lower one (a still-valid cached higher record keeps serving). Results are cached for at most 60 s and never past the record's expiry. Errors: unknown, grace, released or record-less names are "not found"; a chain failure, only invalid records, or a seq rollback is "not verifiable".

**Trust.** The chain view comes from one full node pinned by identity: the bridge's `-seed` (or `-chain/-chain-id`), never an unpinned `role:chain` card from the DHT (anyone can publish one). There are no light-client state proofs yet, so a name is exactly as trustworthy as that full node's chain view. OPEN: state proofs, or a quorum of pinned full nodes.

**Bridge** (`srn proxy`, extension of prototype/firefox/CONTRACT.md):
- Path form `GET /<name>/<path?query>` (the name exactly as written, lowercase) and proxy form `http://<name>.srn/…` (case-insensitive host), with the same `Srn-Bridge-Token` rule. A 52-character label is always a raw id and never reaches the name resolver.
- The bridge resolves the name, tries the record's endpoint hints (subject to the same public-address rule as DHT endpoints: a record cannot point the bridge at loopback, private or link-local addresses unless `-allow-private`), then the DHT endpoint of the server id, and runs the SRN/0.1 handshake pinned to the record's server id.
- After success it adds `Srn-Verified-Peer: <authenticated host id>` and, only when the request named a name AND the resolution was verified AND the handshake authenticated exactly the record's server id, `Srn-Verified-Name: <name>`. Every copy a site sends of either header (any letter case) is stripped first. `T:TestNamesAttackVerifiedNameHeaderForgery`. TESTED.
- Errors: unknown or expired name → 502 `SRN: name not found`; resolution not verifiable → 502 `SRN: name record not verifiable`.
- `srn fetch srn://<name>/path` does the same and prints `(verified name …)` with `-v`.

**Attack tests** (`internal/attacks/names_test.go`, all TESTED): forged record; replayed lower-seq record; record signed by a non-owner; subname without the parent's signature; squatting and front-running; expired-name takeover (including a new owner reinstalling the previous owner's key to revive old records, which the epoch stops); oversized records; `Srn-Verified-Name` forgery by a site; record endpoints aimed at loopback; a name that looks like a raw id.

**Limits.** Records live until their expiry; nothing republishes them when DHT nodes churn (the owner re-runs `srn name set-record`). Eclipse of the DHT can hide a record (resolution fails closed: "not found"), never forge one. Live commitments are bounded by fees and block size, not by a deposit.

## 6. Relay circuits and proof of relay

A circuit is `A → R → B`:
1. A opens an SRN session to R and calls `relay.open{target_id, target_endpoint, cid}`.
2. R checks that channel `cid` pays R, is open and is Conf deep.
3. R dials B (pinned to `target_id`), calls `agent.inbound`, and splices the two sessions.
4. A runs a full SRN handshake with B inside the tunnel, pinned to B's identity. R sees only ciphertext.

Cells on the A–R session: `'D'‖bytes` (data, both directions), `'P'‖JSON token` (payment to R), `'N'‖JSON` (notice).

Metering and fair exchange (`relay.Meter`, `agent.RunClientAgent`):
- R charges `price_per_kib` for tunnel payload in both directions. It forwards only while `bytes_forwarded ≤ paid_bytes + W_c` (W_c = 256 KiB) and blocks or aborts otherwise.
  - Relay exposure ≤ p·W_c: PROVED (A1 T4). TESTED (`T:TestAttackPayerWithholdsRelayPayment`: exactly 8,192 unpaid bytes at W_c = 8 KiB, then abort).
- A pays R for `min(B-receipt bytes, bytes A actually sent) + min(bytes A received, handshake budget + 16 KiB per response)`.
  - Against an honest B, A pays nothing for undelivered bytes (PROVED, A1 T4).
  - Against colluding R+B, A can be charged for bytes it sent that were never delivered, up to p·s_A ≤ the deposit. This residual is inherent: no receipt can prove delivery without trusting B (A1 T4 counterexample).
  - Inflated receipts are capped (`T:TestAttackRelayDropsTrafficEarnsNothing`).
- Self-dealing (one owner as A, R and B) is unprofitable through issuance. See spec/economics.md §1: impossibility of rewarding only real traffic, plus the burn bound. PROVED and TESTED.

## 7. Chain

**Accounts.**
- Address = `H("SRN-ID", suite, pub)`, 32 bytes, with the suite inside the hash. Display form: `srn:<suite hex>:<address hex>`.
- The first outgoing transaction carries the public key; later transactions carry only the signature.
- Replay protection: chain ID and per-account nonce are inside every signed body. TESTED (`T:TestReplayProtection`).

**Transactions** (`chain.Tx`): `transfer`, `channel_open`, `channel_claim`, `channel_refund`, and the name transactions `name_commit`, `name_reveal`, `name_renew`, plus `name_transfer`, `name_update_key` before `names_v2_height` and `name_policy`, `name_cancel`, `name_min_seq` from it (§5c).
- Signing bytes: `E("SRN-Tx-v1", chain_id, type, from, nonce, max_fee, tip, suite, pub, …type fields)`.
- `txid = H("SRN-TxID", signing bytes)`, which excludes the witness.
- Validation order is cheap checks first: chain ID, suite policy, key registration, nonce, fee affordability. Only then the hybrid signature check, which takes about 2.5 ms (`T:TestAttackInvalidTxSpamCost`).
- A session that submits a transaction with a bad signature is dropped.
- All amount arithmetic is overflow-checked (`ErrOverflow`), and the conservation audit after each block runs in big integers. The mempool is capped at 4,096 transactions, and successful signature verifications are cached, so pending transactions are not re-verified.
- A checkpoint segment must satisfy c + n_c ≤ ⌈D/u⌉, both on-chain and at the payee.

**Fees.**
- `fee = base_fee × size + tip`. The base fee is burned; the tip goes to the miner.
- `base_fee` moves at most ±12.5% per block toward a target block size T (the EIP-1559 rule; S§6). Both rules below start from `d = ⌊base_fee·(size−T)/(8T)⌋` (floor division) and floor the new fee at 1. Which rule a block's fee update uses is a consensus parameter, `base_fee_v2_height` (`Params.BaseFeeV2Height`):
  - **v2** (`base_fee_v2_height > 0` and block height ≥ it): `d` is raised to +1 if `size > T`, then clamped to ±max(1, ⌊base_fee/8⌋); the new fee is max(1, base_fee + d). The minimum step of 1 means the fee always rises under above-target blocks and falls under below-target ones, even when ⌊base_fee/8⌋ = 0. TESTED (`T:TestRereviewBaseFeeBlackHoleAtSeven`, `T:TestBaseFeeActivationHeight`).
  - **legacy** (below that height, or `base_fee_v2_height` = 0 or absent): `d` is clamped to ±⌊base_fee/8⌋; the new fee is max(1, base_fee + d). For base_fee < 8 the clamp is 0 and the fee never moves (re-review R-M1). This is the rule of every block mined before the A6 fixes. TESTED (`T:TestA7ReplayPreMergeBaseFeeBlock`).
  - `srn genesis` writes `base_fee_v2_height: 1`, so new chains use v2 from their first block. A params file without the field (every chain created before this parameter, including the live testnet and the stored evidence chains) keeps the legacy rule, and its blocks replay exactly as mined. The two rules agree whenever base_fee = 1 and size ≤ T. Every stored chain (`evidence/live`, `evidence/live-postfix`, `evidence/global`) satisfies that, so these histories are valid under both rules (`T:TestOldChainReplays`). An existing chain switches to v2 only by an agreed upgrade that adds `base_fee_v2_height` = a future height to the params of every node.
- Size counts the body plus witness: 11.4 KB for a registered SIG-HYB-1 transfer.

**Blocks.**
- Header: `{chain_id, height, prev, tx_root, state_root, time, target, miner, nonce, cycle}`.
- `tx_root` commits to each txid and the hash of its witness. `state_root` commits to every account and channel; from `names_v2_height` it is `H("SRN-State-v2", flat_root, names_root)` so a name can be proven against a header (§5c.1).
- Full validation: linkage, timestamp (strictly increasing, at most min(2 min, half-life/4) in the future; a miner waits for its clock before building on a tip stamped at that limit), target (recomputed), PoW, every transaction, size, state root, and a conservation audit after every block. TESTED (`T:TestInvalidBlocksRejected`).

**Proof of work** (A2 §2):
- Cuckoo cycle over a bipartite graph with N = 2^e edges. Edge i = AES-256_K(i) with K = SHAKE256(header_hash, nonce); each endpoint is a 64-bit half taken mod N.
- A solution is L strictly increasing edge indices forming one L-cycle, and `H("SRN-POW", header_hash, nonce, edges) ≤ target`.
- Verifier: L AES calls plus a walk (p95 1.8 µs, A2). The verifier accepts exactly one simple L-cycle (PROVED, A2).
- Prototype: e = 15, L = 12. Production candidate: e = 29, L = 42, 168-byte proofs. Expected cycles per graph μ = (n)_ℓ²(M)_L/(L n^{2L}) ≈ 1/L (PROVED, A2 Theorems 3–4; recomputed in SIM `check_a2.py`).
- **Quantum.** Every efficiently verifiable rare-event PoW, hash-based or not, admits amplitude amplification in O(1/√p) evaluations (PROVED, A2 Theorem 1). "Not weakened by quantum speedups" is therefore **impossible as specified**.
  - What the graph PoW changes: each coherent attempt must run a reversible graph solver, needing large quantum memory in a direct implementation. A quantum miner's advantage is also capped by the number of sequential Grover iterations that fit in one block interval: H_T ≈ 4τ/t_G², independent of difficulty (A2 §1).
  - No lower bound on quantum cost for this graph is known (A2: FALSE that the full workspace is required in qubits). OPEN.
  - Tromp's README claim of Grover immunity is unsupported (S§5).
- **ASIC resistance and energy:** not established (A2). Memory-bound, with a time–memory tradeoff that a 2025 result narrowed (S§5). Energy per block = P_net·τ. OPEN, unmeasured.
- **Useful work** (verifying receipts or transactions as the lottery) is rejected. Deterministic validation cannot be a scarce, non-grindable, Sybil-resistant lottery (PROVED, A2 Theorem 5).

**Difficulty.**
- Integer ASERT (aserti3-2d adapted, A2 §3), anchored at genesis: `A_next = A_1·2^{(t_i − t_0 − iτ)/H}` with a cubic approximation of the fractional power. A = target + 1.
- Pure integer arithmetic, so every platform computes the same result. TESTED against all of A2's vectors (`T:TestASERTVectors`).

**Fork choice.**
- Heaviest chain by Σ⌊2^320/A⌋, with uniform random tie-break on equal work (A2; selfish-mining γ = ½ in the two-branch model).
- A reorg swaps to the stored post-state of the new tip. TESTED (`T:TestReorgRemovesClaimAndStateFollows`).

## 7b. Network of full nodes (added for the "make it global" goal)

- **Peers.** Full nodes publish cards under `role:chain` and find each other through the DHT, holding up to 16 peers each (`internal/p2p`).
- **Gossip.** A newly accepted block or admitted transaction is flooded to all peers. Already-known items are answered with `known` and not forwarded, so flooding terminates. A received item is stored or forwarded only after full validation.
- **Sync.** `p2p.tip` reports a peer's tip. `p2p.blocks_after(locator)` returns up to 64 blocks after the first locator hash on the peer's best chain. The locator is exponentially spaced. The syncing node puts its last received hash first in the next locator, so it can walk a peer's side branch that is heavier but not yet its own best chain.
- **Reorg handling.** Transactions from abandoned blocks return to the mempool, and pending transactions that become invalid are pruned.
- **Persistence.** Every accepted block, on any branch, is appended to `blocks.jsonl` and replayed with full validation at startup. Payees write each improved token atomically to `tokens/<cid>.json`, and on restart claim every channel that is still open.
- **NAT traversal.** An agent started with `-nat` has no listener.
  - It parks up to 2 outbound SRN sessions at a relay (`relay.listen`; at most 4 per identity at the relay) and publishes the signed endpoint `relay:<relay id>@<addr>`.
  - On `relay.open` for such a target, the relay wakes a parked session with a `CIRCUIT` record instead of dialing. The end-to-end handshake then runs inside it.
  - Nodes with such endpoints stay out of DHT routing tables but their records are stored.
- **Joining.** A node joins knowing only a seed's address and root ID (`-seed-id`); the seed is pinned like any peer. It advertises its public address with `-advertise`.
- **Status.** TESTED on one machine with independent processes (`testnet.sh`, `crash_test.sh`, multi-node `run_demo.sh`). Not yet run across real separate hosts (BLOCKERS B7). Blocks are pushed whole: fine for a testnet, while announce-then-fetch (inv/getdata) would save bandwidth at scale.

## 8. Payment channels (unidirectional hash chains)

**Open.**
- P signs `channel_open{payee Q, deposit D>0, unit u>0, anchor w_0, n, expiry T}`.
- `cid = H("SRN-Cid", P, nonce)`, so each nonce gives one channel and one escrow debit.
- T must exceed the current height + Δ_safe + 1.

**Chain.** `w_n` comes from a seed. `w_{i−1} = H("SRN-HC", cid, base, i, w_i)`, a tweaked hash so every position in every channel is a distinct target. Paying k units means revealing `w_k`.

**Checkpoints.**
- P can sign (SIG-HYB-1) `Checkpoint{chain_id, open = OpenCommit(all open terms), cid, base c, anchor a_c, n_c}`, which starts a new segment at absolute base c.
- Binding the chain ID and the open terms prevents cross-chain and cross-terms replay (A3 §3). `T:TestCheckpointClaim` includes a rejected checkpoint signed for another chain.

**Payee verification.**
- Incremental: one hash per new unit, measured at 410 ns (`BenchmarkHashChainStep`), about 2.4M units/s per core.
- Rejects non-increasing tokens, tokens beyond the deposit, and tokens deeper than the consensus check cap `MaxCheckDepth = 65,536`. A deeper token would be valid but unredeemable (A3 §3).

**Claim** (payee only).
- Valid iff the channel is open and `height + Δ_safe < T`, the walk from the preimage (through the checkpoint, if any) reaches the anchor, and depth ≤ min(n_c, MaxCheckDepth).
- Settles x = min(units·u, D) with monotone rounding: burn ⌊αx⌋ + ⌈(b−α)x⌉, issue ⌊αx⌋; the rest of the deposit returns to P. Closes the channel.

**Refund** (payer only). Valid iff the channel is open and `height ≥ T`.

**Results.**
- Overclaim needs a chained preimage: ≤ (2q+L+1)/2^256 classically and ≤ ((2q+1)² + 4(q+L)²)/2^256 quantumly in the random-function model (PROVED, A3 Theorem HC).
- A payee cannot claim more than released; a payer cannot revoke a released payment; a second checkpoint at the same base gives the payee a choice, never a loss (PROVED, A3 Theorem P).
- Conservation and single payout (PROVED, A3 Theorem L; model-checked, TLA; enforced by `State.Audit`).
- Forged, wrong-depth, cross-channel and replayed tokens are rejected (`T:TestForgedAndOverClaimsRejected`, `T:TestAttackDoubleSpendAcrossChannels`).
- **No stale-state problem.** Unlike revocation-based channels such as Lightning, a later token is always worth at least as much, so the payer has no old state to publish.

**Payee policy** (wallet rules; required for safety):
1. Accept tokens only once the open has Conf > D_r confirmations, i.e. k from §10 for the chosen adversary. With Conf ≤ D_r the payer double-spends the funding (TLA `conf2_neg`).
2. Stop accepting new tokens after the claim deadline P.
3. Broadcast the claim by `P = T − 2 − Δ_safe − M − R(D_r + 1 + M)`, for M blocks of censorship and R reorgs of depth ≤ D_r. This boundary is exact at five TLC points.
   - A3 Theorem T gives the probabilistic form: h₀ ≤ T − Δ_safe − (δ + r + 1), with the reorg margin d in Δ_safe.
   - The two derivations agree where their adversary models overlap.
4. The prototype implements a claim watchdog (`agent.Node.Watch`) at margin 60 blocks. A failed claim is retried with backoff (1 s doubling to 30 s) until it confirms, the channel closes, or the consensus deadline passes; a retry first reconciles the previous claim tx so it is never submitted twice (`T:TestA7ClaimRetriesAfterTransientFailure`).
5. Payee state (the shared payee, saved token, claim and watch state, relay meter) is keyed by the open commitment `o` over the cid and all funding terms, not by cid alone: two branches can open the same cid with different terms. After a reorg to other terms the old payee stops accepting and serving, and its saved token is moved to `tokens/superseded/`, restored if the chain returns to its opening (`T:TestA7PayeeBoundToChannelTerms`).
6. A relay with a data directory records a byte reservation per opening before it forwards those bytes, and a restarted relay starts the channel's meter from that reservation and the saved token's units, so a channel never gets a second credit window across restarts. A relay without one refuses channels that were already payable when it started (`T:TestA7RelayUsageSurvivesRestart`).

**Δ_safe = 0.** A consensus-level gap only moves the payee's deadline down one block per block of gap (TLA `ds2` vs base; A1 T10; A3). The margin belongs in the wallet rule.

## 9. Parameters

| parameter | production | prototype demo |
|---|---|---|
| block interval τ | 120 s (A2) | 1 s |
| ASERT half-life | 172,800 s | 20 s |
| PoW (e, L) | (29, 42) | (15, 12) |
| max block / fee target | 2 MiB / 1 MiB (A2) | 4 MiB / 1 MiB |
| ε, b, α | 2 %/yr, 3 %, 1 % (A1) | same |
| blocks per year N | 262,800 | 525,600 (A1 reference) |
| Δ_safe | 0 | 0 |
| W_c (relay credit window) | 256 KiB | 256 KiB |
| MaxCheckDepth | 65,536 | 65,536 |
| name term / grace / fees | v0.1: §5c.2 defaults; v0.2: council table, rescaled to the block time (§5c.1) | v0.2: 262,800 / 21,600 blocks, rent ⌈S₀/10^min(8,L+3)⌉ |

## 10. Finality

| layer | when final | assumption |
|---|---|---|
| hash-chain payment | immediately on verifying the preimage (µs), as a conditional right to claim | funded open is k-deep; payee claims by its deadline; chain live (A2 §3; A3) |
| channel open / claim / transfer | k confirmations. At ε = 1e-6, k = 12, 28, 69 for adversary share q = 10, 20, 30 %: 24, 56, 138 min at τ = 120 s | Rosenfeld race model, constant difficulty (PROVED, A2 Theorem 6; recomputed). No finite k gives finality under arbitrary partitions (A2) |
| funding + settlement together | ε_open + ε_close by the union bound | same |

## 11. Throughput

- **On-chain.** A registered hybrid transfer is about 11.5 KB, so capacity is **0.75 transfers/s at the 1 MiB fee target and 1.5 transfers/s at the 2 MiB cap** (PROVED arithmetic, A2; recomputed).
  - Post-quantum signature size is the binding constraint: 11,173 of every 11,520 bytes are signature.
  - Production numbers need a binary wire format; the prototype's JSON is 33% larger (A2).
- **Off-chain.** A channel open/close pair amortizes over every payment in its lifetime. If the chain spends r tx/s on channels and each carries n̄ payments, settled volume is r·n̄/2 payments/s.
  - At 0.75 tx/s: **37,500 payments/s at n̄ = 10^5** and 375,000 at n̄ = 10^6.
  - Each channel is limited only by the payee's CPU: about 2.4M payment units/s per core.
- **Verdict.** On-chain throughput is deliberately tiny, and the design relies on long-lived channels. Phase 2 must compress post-quantum witnesses. Candidates: STARK-aggregated signature verification, or stateful hash-based keys whose index is the account nonce. Both are research (REPORT §5).

## 12. Edge cases (decided)

| case | rule | status |
|---|---|---|
| zero deposit / unit / n | open rejected | TESTED |
| zero-unit claim | allowed: refunds everything to the payer and closes; only the payee can make it | TESTED (payee-only) |
| claim and refund in one block or across forks | disjoint windows; the first settlement closes the channel; no state allows both | PROVED (TLA, A3 L) |
| simultaneous claims | first included wins; later ones fail (channel closed) | TESTED |
| payer offline | no effect on the payee | by construction |
| payee offline past its deadline | payee loses the unclaimed amount (explicit assumption A3 in design-brief) | ASSUMED |
| relay offline mid-circuit | A's session breaks; A has paid only for acknowledged bytes; R claims its best token | TESTED (abort path) |
| network partition | each side may build a chain; the heavier one wins on heal; transactions on the losing side return to the mempool; no finite k is safe across an unbounded partition | PROVED limit (A2) |
| reorg removes a claim | payee re-submits; safe iff the policy deadline holds | model-checked (TLA) |
| funding reorged away | payee accepts tokens only after Conf > D_r | model-checked (TLA) |
| suite retired with an open channel | channel must settle before H, or its predicate is grandfathered | PROVED requirement (A3 M) |
| duplicate DHT records | highest seq per author wins | TESTED |
| expired cert or card | rejected | TESTED |

## 13. Wallets

- **Keys.** One 32-byte master seed per wallet. SHAKE256 derives each key, deterministically per suite.
- **Backup.** The seed itself: 24 words from a 2,048-word list with a SHA3 checksum, BIP-39-like but with no PBKDF2-HMAC-SHA512 stretching required. Not implemented.
- **Recovery.**
  - Re-derive the keys.
  - A payer re-derives its channel hash chains, because channel seeds are `KDF(wallet seed, cid)`.
  - A payee must back up its best token per channel; it is the payee's money. The prototype keeps it in memory only. OPEN for production.
- **Social or threshold recovery.** OPEN. No standardized PQ threshold signature exists.

## 14. Component status summary

| component | status |
|---|---|
| hybrid signatures | PROVED (EUF, A3) + TESTED |
| transport handshake | PROVED (PV symbolic, A3 computational) + TESTED |
| record layer | TESTED |
| identity / cards / attestation | TESTED. Model attestation is an accountable claim (ASSUMED); weights cannot be remotely verified without classical-crypto TEEs (OPEN) |
| DHT | integrity TESTED; Sybil/eclipse availability OPEN |
| messaging, schema, injection containment | TESTED (payment path); model judgement OPEN |
| relay metering | PROVED bounds (A1 T4) + TESTED; R+B collusion residual ≤ p·s_A (stated) |
| chain validity, replay protection, conservation | TESTED + PROVED (A3 L, TLA) |
| PoW verifier correctness | PROVED (A2) + TESTED |
| quantum-immune PoW | **impossible as specified** (A2 Theorem 1); graph PoW quantum cost OPEN |
| difficulty / fork choice | TESTED (vectors); selfish-mining threshold 1/4 at γ = ½ (PROVED in model, A2) |
| channels | PROVED (A3 HC, P, L, T) + model-checked (TLA) + TESTED |
| finality depths | PROVED in the Rosenfeld model (A2) |
| throughput | arithmetic PROVED; production numbers CONJECTURE until a binary wire format is measured |
| SRN Names (chain, records, resolver, bridge) | v0.2: TESTED (unit + attack tests, local two-node end-to-end with SPV); names Merkle proofs against headers TESTED; chainwork-rate rule UNTESTED DESIGN; hard fork on the live chain not yet run. v0.1: TESTED; pinned-node trust |
| economics | see spec/economics.md |
