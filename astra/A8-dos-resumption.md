# SRN handshake admission and browser resumption

Put a global budget in front of post-quantum work. On an reference machine the SRN/0.1 responder spent **417 µs** producing M2 after a fresh client spent **52.5 µs** on M1. Issuing a cookie for the same size of hello took **3.0 µs**. On TCP a connected peer can return a cookie. The proposed listener therefore combines a one-use challenge, an adjustable puzzle under load, and a global limit on expensive admissions. For browser reconnects, use a single-use ticket bound to the original identities and a fresh ML-KEM exchange. The proposal removes both certificate flights from a resumed connection and lets the browser send its first authenticated record after one round trip. This checkout implements SRN/0.1. [Transport](../prototype/internal/transport/transport.go) · [Listener](../prototype/internal/netx/netx.go) · [Benchmark](../prototype/internal/transport/bench_a8_test.go)

## Measured CPU and wire size

Each sample ran the production `Client` and `Server` to completion. The client pinned the responder. Both used the runtime's ML-DSA-87 and SLH-DSA-SHAKE-256s root profile (0x0202), including actual hybrid certificate verification. Certificate issuance happened before timing. An in-memory stream handed control between the roles at their normal blocking reads. The CPU clock was process user plus system time from `getrusage`, with GOMAXPROCS set to one. It includes framing, crypto, allocations and runtime work during each turn. The four-byte frame lengths are included in the wire counts. There were no sockets or concurrent handshakes. [Benchmark harness](../prototype/internal/transport/bench_a8_test.go) · [Root profile](../prototype/internal/agent/runtime.go#L67) · [Certificate verification](../prototype/internal/ident/ident.go#L87)

| Turn | What ran | CPU µs per handshake, runs 1 / 2 / 3 | Median µs | Frame bytes sent |
|---|---|---:|---:|---:|
| Initiator creates M1 | Fresh ML-KEM-1024 key, nonce, encode and transcript | 53.321 / 50.755 / 52.536 | 52.5 | 1,638 |
| Responder reads M1 and writes M2 | Parse, encapsulate, sign with ML-DSA-65, encrypt certificate and Finished | 436.651 / 415.208 / 416.718 | 417 | 44,088 |
| Initiator reads M2 and writes M3 | Decapsulate, verify certificate, pin and session signature, sign M3, install keys | 603.355 / 599.935 / 595.221 | 600 | 42,480 |
| Responder reads M3 | Verify client certificate, session signature and Finished, install keys | 187.897 / 192.543 / 188.758 | 189 | 0 |

Measured on December 6, 2026, with Go 1.27.1 on the reference platform. The source baseline was `private revision`. The three runs completed 321, 322 and 330 handshakes. Ratios below divide stage medians. In every run, creating M1 cost less than each later turn and issuing a cookie cost under one tenth of producing M2, as predicted. The current framed handshake totals **88,206 bytes**. The measured M2/M1 wire ratio of 26.9 agrees with the specification's rounded 27. [Transport specification §3](../spec/protocol-v0.1.md#L81) · [Reproduction command below](#reproduce-locally)

**One IP and many IPs.** For any fixed count of admitted, fresh-key exchanges of the measured type, initiator/responder CPU through M2 is **0.126** for either source distribution. The reciprocal is **7.93**. Across completed handshakes the initiator costs about **652 µs** and the responder **605 µs**, for **1.08** initiator/responder. A hostile peer has no protocol obligation to perform fresh key generation. The actual attacker/defender CPU ratio for a flood is therefore **undetermined** for both source distributions. Local fresh-key timings cannot establish that denominator or a live saturation rate. [Client and server ordering](../prototype/internal/transport/transport.go#L152)

| Current control | One source address | Multiple source addresses |
|---|---|---|
| Admission before reading | One bucket, burst 200 and refill 20/s | Each observed IP has its own bucket |
| In-progress work | Shares a listener-wide cap of 64, with a 5 s handshake deadline | All sources share those same 64 slots |
| Established connections | Up to 64 for one IP, subject to listener capacity | Up to 512 in total |

The server takes a handshake slot before its first buffered read and holds it through verification of M3. The established-session caps run afterwards. A concurrency limit bounds occupied slots. Their turnover depends on arrivals, work and waiting time. Changing the number of addresses changes admission and fairness. It leaves the cryptography of an admitted exchange unchanged. [Listener admission and session accounting](../prototype/internal/netx/netx.go#L139)

## Admission before encapsulation or signing

In the proposed version, an unknown full-handshake client gets one Retry on its existing TCP connection. A bounded pool of pre-authentication sockets reads a length prefix and a strictly sized hello, with a 2 KiB pre-authentication frame ceiling. The listener does cheap framing and suite checks, hashes the hello, then issues a token. It retains a random 16-byte socket nonce and the original deadline. It can discard the hello. A generic stateless token bound only to an IP and a time window could be presented repeatedly in that window. Binding this token to the socket and accepting one echo makes the challenge single-use without a shared spent-token database. The issuance is stateless with respect to the challenge contents. TCP still carries per-connection state.

Use the project's four-byte big-endian frame length and length-prefixed field encoding `E`. Hashes use SHA3-256 with distinct labels. `MAC` is HMAC-SHA3-256. The proposed magic is the eight bytes `SRN/0.2\0`. Hashes cover canonical frame payloads, excluding the outer length. Require the exact field count and widths and reject trailing bytes. The existing 0.1 parser rejects this new wire version. [Encoding and suites](../spec/protocol-v0.1.md#L15) · [Current parser](../prototype/internal/transport/transport.go#L231)

```text
F1     = magic || E("F1", suites[8], ekI[1568], nI[32])
digest = H("A8/hello", F1)
tag    = MAC(cookieKey[kid], E("A8/cookie", listenerID[32], sourceIP[16],
             socketNonce[16], digest, kid[u8], expires[u64], d[u8]))
Retry  = E("Retry", kid, expires, d, tag[32])
Echo   = E("Echo", F1, Retry, solution[u64])
Tgate  = H("A8/admitted", digest, Retry, solution)
```

`sourceIP` is the listener-observed address in canonical 16-byte form, with IPv4 mapped into IPv6. Times are Unix seconds. Check the current or immediately previous cookie-key epoch, server expiry, socket binding and tag in constant time for the MAC comparison. The cookie expires no later than the original handshake deadline. At difficulty zero the canonical solution is zero. At positive difficulty, the first `d` bits of `H("A8/work",tag,solution)` must be zero. The browser accepts one challenge, enforces its own difficulty ceiling and work budget, and aborts on excess. This matters because the responder has yet to prove its identity.

After validation, acquire a global work token and a PQ worker slot before parsing the KEM key, encapsulating or signing. Seed the existing M2/M3 transcript with `Tgate` in place of its M1 prefix. Both signatures and Finished messages then cover the exact hello, Retry and solution. Keep the original responder certificate and root pin check before the client releases its encrypted identity in M3. A Retry carries no identity and grants no authority to change the pin. The full-handshake model checks the ordering and active-network identity hiding. It treats solving as a public operation and the observed addresses as labels. Returning a token gives no proof of the responder's identity or of exclusive control of an IP. [Retry roles](../formal/resumption/full.pvl) · [Identity query](../formal/resumption/identity.pv)

Release CPU slots while awaiting bytes. Separately bound pre-authentication sockets, pending M3 state, established sessions and the total deadline. Charge the global budget for certificate verification too. Reserve a share for valid ticket holders and retain per-source limits for fairness. If the global PQ-start bucket has burst `B` and refill `g` starts/s, it admits at most `B + g·Δ` starts in any interval of `Δ` seconds, across all addresses. Choose its rate from the operator's CPU budget and measured tail costs. A fresh address or a solved puzzle cannot increase this bound. TCP accept capacity, bandwidth and competition for the available service remain deployment concerns.

| Proposed primitive | CPU µs/op, runs 1 / 2 / 3 | Median µs |
|---|---:|---:|
| Issue, including fresh socket nonce, hello hash and MAC | 3.211 / 2.982 / 2.999 | 3.00 |
| Verify valid cookie, including rehash and constant-time comparison | 2.791 / 2.808 / 2.783 | 2.79 |
| Compute one puzzle hash | 0.2150 / 0.2153 / 0.2146 | 0.215 |

Stopping at cookie issuance spent about **1/139** of the CPU used to produce the original M2. A reachable client can return a difficulty-zero cookie immediately. Under the independent uniform-hash assumption, a classical client needs an expected `2^d` trials for positive difficulty, and the responder checks one hash. For illustration, `d=12` puts a fresh client at about **933 µs** (`52.536 + 4096 × 0.215`) against **423 µs** (`2.999 + 2.791 + 0.215 + 416.718`) through M2. This **2.21** client/responder ratio is a same-Mac estimate for one admitted exchange. It excludes I/O, puzzle-loop overhead, rate accounting and small changes to transcript framing. The benchmark times the primitives. Hardware differences and parallel search make a fixed difficulty a poor substitute for the global budget. [Admission benchmarks](../prototype/internal/transport/bench_a8_test.go)

## One-round-trip browser resumption

The bridge currently resolves a name, pins the resulting peer, calls `web.open` and closes the upstream connection after forwarding one request. It sends `Connection: close`. The origin already has a bounded keep-alive loop. A bridge can first reuse an idle authenticated connection within the same browser partition after fully consuming a framed response. When a new connection is needed, the following ticket resumes the original authorization. The one-round-trip figure ends when the initiator can first send application data. TCP setup, the existing `web.open` RPC and HTTP response time are separate. [Bridge dial and forwarding](../prototype/internal/web/web.go#L638) · [Origin keep-alive](../prototype/internal/web/web.go#L292) · [Firefox notes](../prototype/firefox/CPP-NOTES.md#L168)

**Issue.** After full mutual authentication, derive a 32-byte exporter `X = KDF("A8/export",ss,32,Tfull)` and sibling grant key `KG = KDF("A8/grant",ss,32,Tfull)` before erasing the full KEM secret. `Tfull` is the final transcript hash and `SIDfull` is its existing session identifier. The responder issues only after accepting M3 and authorizing the web service. It selects up to eight independent random 32-byte handles, stores their PSKs and metadata under global and per-peer cache limits, and sends one encrypted grant for that parent. A cache entry expires at the earliest of ten minutes from full authentication, either original certificate's expiry, or an applicable authorization deadline. Capacity eviction, restart, policy invalidation or exhaustion leads to fresh full authentication. A resumed session cannot extend or replenish these grants. [Current key installation and erasure](../prototype/internal/transport/transport.go#L309)

```text
C = H("A8/context", version, suites, networkID, "web.open",
      initiatorRootID, responderRootID, H("A8/certI",certI), H("A8/certR",certR),
      SIDfull, policyEpoch, expires)
P[h] = KDF("A8/ticket", X, 32, C, h)
Grant = E("G", AES-256-GCM(KG, zero96, AD=E("A8/grant",SIDfull),
                          plaintext=E(policyEpoch[u64], expires[u64], C[32], h1, ..., hn)))
```

The single grant ciphertext per parent permits the fixed nonce under its dedicated key. The issuer supplies its policy epoch inside that authenticated grant. Keep both parent certs, their validity, the current peer pin and the full scope alongside the ticket. On receipt, decrypt, recompute `C` from authenticated local state and reject duplicate handles, the wrong scope or excessive expiry. At use, both ends recheck their current clock, pin, suite and authorization policy. The browser additionally keys its cache by local identity, network, top-level partition, profile/private context, requested origin and current resolved server ID. Revalidate the name binding on each use under the existing resolution policy. A transferred name, changed pin or different partition cannot borrow an old ticket. A resumed peer presented to `web.open` must carry the retained credential. [Browser name and pin checks](../prototype/internal/web/web.go#L620) · [Certificate validity and suite policy](../prototype/internal/ident/ident.go#L87)

**Reconnect.** The client removes one unused ticket from its local pool, creates a fresh ML-KEM-1024 key pair and sends R1. The listener applies bounded framing and a lookup/MAC budget before looking up the opaque handle. Verify the binder, check current policy, reserve global capacity and atomically take the same live ticket before encapsulating. Invalid binders do not consume tickets. Only one concurrent valid redemption can win. In a multi-worker listener, route a handle to one owner or use a shared atomic take. Discard the cache on loss of ownership or replay state. Use the same wire failure for a missing, spent, expired or unauthenticated ticket. No PSK or identity travels in the clear.

```text
B1 = magic || E("R1", suites, h[32], ekI[1568], nI[32])
b  = MAC(KDF("A8/bind",P,32,C), H("A8/R1",B1))
R1 = magic || E("R1", suites, h, ekI, nI, b[32])
T1 = H("A8/bound", B1, b)

(Z,ct) = ML-KEM-1024.Encaps(ekI)       // fresh responder randomness
T2 = H("A8/R2", C, T1, "R2", ct, nR[32])
U  = KDF("A8/psk-input", P, 32, T2)
V  = KDF("A8/kem-input", Z, 32, T2)
M  = KDF("A8/mix", U XOR V, 32, T2)
fR = MAC(KDF("A8/finR",M,32,T2), T2)
R2 = E("R2", ct[1568], nR, fR[32])

TR = H("A8/R-finished", T2, fR)
fI = MAC(KDF("A8/finI",M,32,TR), TR)
R3 = E("R3", fI[32])
TF = H("A8/final", TR, "R3", fI)
KI = KDF("A8/traffic-I", M, 32, TF)
KR = KDF("A8/traffic-R", M, 32, TF)
SID = H("A8/SID", TF)
```

The client decapsulates with its ephemeral private key and verifies `fR` before sending R3. It can append its first encrypted application record in that flight. The server dispatches it only after verifying `fI`. Each direction starts a fresh record counter at zero under its new traffic key. Erase spent PSKs, ephemeral private material, KEM secrets and intermediate keys when their last use finishes. The three proposed frames occupy **1,710 + 1,654 + 46 = 3,410 bytes**, about **96% fewer** than the measured full handshake. This is a format calculation, excluding the earlier grant, TCP and application traffic. Resumption CPU and browser latency await implementation. [ML-KEM and record profile](../spec/protocol-v0.1.md#L83) · [Resumption roles](../formal/resumption/ticket.pvl)

**Replay and compromise.** R1 carries no application data. A recorded R1 may race its owner and spend that handle, but the fresh responder challenge and client Finished still gate delivery. On failure, discard the ticket and allow one newly pinned full handshake at the same version and security policy before any application bytes have been sent. Never automatically repeat a request after transmission. Zero-RTT would allow replay-sensitive effects before the fresh KEM exchange, including effects hidden behind an HTTP GET or a paid relay. It would also encrypt early data solely under previously issued secret material. This design accepts zero early application bytes.

The PSK authenticates the original identity pair. A stolen live PSK can impersonate a holder to either endpoint until the ticket is consumed or expires. Fresh KEM entropy protects previously completed connections after later disclosure of PSKs and signing keys, assuming erasure and the proposed combiner. A deterministic PSK ratchet alone cannot introduce fresh entropy after its current state is copied. Both the new KDF labels and the input combiner need a computational review. The symbolic model represents the combiner as an ideal two-input function.

The clear handle is a temporary pseudonym. Encrypted issuance and single presentation avoid a stable client identifier across successful reconnects. Retransmissions of the same hello are linkable. Address, timing, traffic volume and browser behavior can still correlate visits. Later disclosure of the parent grant key can link recorded handles back to the parent session. The full-flight identity equivalence query covers two initiators pinning the same responder. Resumption unlinkability is a separate, unproved property.

## What ProVerif checked

The repository's local ProVerif 2.05 ran the models. The full model extends the existing SIGMA-I roles with a connection-bound Retry and two sibling full-session keys. The ticket model checks the encrypted grant, fresh KEM, binder, single-use admission and both Finished messages over an adversary-controlled channel. An ideal atomic take represents the ticket cache. Two concurrent requests can validate a binder, but only one can start the KEM operation for that handle. [Original handshake](../formal/proverif/handshake.pv) · [Full handshake with Retry](../formal/resumption/full.pvl) · [Ticket protocol](../formal/resumption/ticket.pvl)

| Model | Result |
|---|---|
| [Retry and exporter](../formal/resumption/retry.pv) | All 10 safety queries held. They cover secret application data in both directions after later signing-key disclosure, mutual injective agreement, one PQ start per matching issued challenge, matching exporter and grant keys, and secrecy of those keys at both honest endpoints. The additional witness reached responder acceptance. |
| [Initiator identity](../formal/resumption/identity.pv) | Observational equivalence held when either of two initiators pinned the same responder across the Retry and full handshake. |
| [Resumption](../formal/resumption/resume.pv) | All 7 protocol safety queries held. The peer agreement and payload claims cover the modeled honest pair. Each spend had a unique grant. An honest-pair spend matched a client offer. Each side agreed on its peer's flight or traffic key. Each accepted application record had a unique matching send. Both directional payloads stayed secret after phase-one release of the ticket PSK, original exporter, grant key and signing keys. The delivery witness succeeded. |
| PSK-only control in the resumption model | A separate value encrypted solely under the ticket PSK stayed secret in phase zero and became readable in phase one. This also checks that the compromise path actually runs. |
| [End-to-end delivery witness](../formal/resumption/composed.pv) | ProVerif reconstructed one honest execution through Retry, the full pinned handshake, encrypted ticket issuance, resumption and delivery of the first application record. The private channel in this driver selects honest delivery. The other three models use an adversary-controlled public channel. |

The unbounded resumption checks use an authenticated full-session interface. The Retry model verifies the corresponding key agreement and secrecy. The interface includes a client whose full M3 was lost, and immediately reveals both parent keys for sessions with a dishonest peer. The direct public-network confidentiality query reached its 90 CPU-second limit (exit 152) without a verdict. The modular results establish the stated symbolic properties under that interface. The model abstracts root-certified session keys as signing principals and checks one handle per grant in a fixed policy and validity window. Resource exhaustion, expiry enforcement, cache durability, batching and the concrete XOR/SHAKE construction remain implementation or computational checks. [Full-session contract and queries](../formal/resumption/resume.pv) · [Direct composition](../formal/resumption/joint.pv)

## Reproduce locally

From the repository root, the following uses the installed toolchain and bundled verifier.
```sh
(
  cd prototype
  env GOMAXPROCS=1 GOFLAGS=-p=1 GOTOOLCHAIN=local \
    GOPROXY=off GOSUMDB=off GOTELEMETRY=off go test -count=3 -run='^$' \
    -bench='^BenchmarkA8' -benchtime=350ms -cpu=1 ./internal/transport
)
pv=formal/tools/proverif2.05/proverif
models=formal/resumption
"$pv" -lib "$models/full.pvl" "$models/retry.pv"
"$pv" -lib "$models/full.pvl" "$models/identity.pv"
"$pv" -lib "$models/full.pvl" -lib "$models/ticket.pvl" "$models/resume.pv"
"$pv" -set traceDisplay short \
  -lib "$models/full.pvl" -lib "$models/ticket.pvl" "$models/composed.pv"
(
  ulimit -t 90
  "$pv" -set traceDisplay short \
    -lib "$models/full.pvl" -lib "$models/ticket.pvl" "$models/joint.pv"
)
```

The network-denied Go check passed the full transport package and the chain, event log, names, PQ crypto, relay, STB and verifier test packages. The payment package compiled and reported no tests to run. All 18 Go packages and their tests compiled for the host platform, `go vet ./...` passed, the new benchmark was gofmt-clean and the prototype's forbidden-import check passed. The full integration suite includes real socket listeners and was outside this offline run. [Project test commands](../prototype/README.md#L45) · [Transport tests](../prototype/internal/transport/transport_test.go)
