# A8 · DHT replica availability and name freshness

**SRN has no demonstrated cost to eclipse a chosen key or node at 100, 10,000 or 1,000,000 honest nodes.** Even with the identity count, bucket size and concurrency fixed, one reader can reach a current replica while another reader's known routes reach none. Measure that overlap before assigning an availability guarantee. The security specification marks disjoint lookup paths as open. Implementation reviewed at `private revision`. [Security specification](../spec/security.md#L22) · [DHT lookup](../prototype/internal/dht/dht.go#L533)

**One routing defect was confirmed with a single honest peer.** The DHT continued advertising its signed contact card after it expired. Fixing contact expiry and measuring read/write overlap take priority over increasing puzzle difficulty. [Contact admission and selection](../prototype/internal/dht/dht.go#L105) · Gated regression (omitted from the public snapshot)

## What an honest identity costs

The routing ID hashes the root key suite and public key. A separate domain-separated SHA3-256 hash binds the admission nonce to that ID. The signed card covers the nonce. Renewing a session under the same root preserves its routing position and the puzzle solution at the same difficulty. Changing the nonce leaves the routing position fixed. Root keys are self-chosen, so admission supplies no evidence that operators or their positions are independently sampled. [Root identity](../prototype/internal/ident/ident.go#L68) · [Key digest](../prototype/internal/pqc/pqc.go#L302) · [Signed card](../prototype/internal/ident/ident.go#L307) · [Puzzle](../prototype/internal/ident/ident.go#L359)

For difficulty `b`, an independent uniform digest qualifies with probability `p = 2⁻ᵇ`. The mean is `1/p` evaluations. The 95th percentile is the smallest integer `t` with `(1−p)ᵗ ≤ 0.05`. The last column sets an illustrative five-second budget for the puzzle portion of honest enrollment. [Numerical model](../sim/dht_eclipse_a8.py)

| Bits | Mean hashes | 95th percentile, hashes | Minimum hashes/s for five-second p95 |
|---:|---:|---:|---:|
| 16 | 65,536 | 196,327 | 39,266 |
| 20 | 1,048,576 | 3,141,252 | 628,251 |
| 24 | 16,777,216 | 50,260,046 | 10,052,010 |

Moving from 16 to 24 bits multiplies expected enrollment work by 256. On either CPU or GPU, puzzle time is the hash count divided by that device's sustained rate for SRN's encoding. Key generation, signatures and network admission add time. This review has no matched CPU/GPU benchmark, so the table gives the rate an honest device would need. [Puzzle implementation](../prototype/internal/ident/ident.go#L354) · [Deployment guidance](../prototype/RUNNING.md#L103)

## What the reader actually queries

A publisher stores the record locally and attempts up to eight of its closest contacts. The agent reports success with one or more remote acknowledgements. A reader checks its local store and looks for the highest valid sequence for the on-chain owner and epoch. [Publisher](../prototype/internal/dht/dht.go#L362) · [Acknowledgement rule](../prototype/internal/agent/names.go#L362) · [Name lookup](../prototype/internal/dht/dht.go#L379) · [Resolver](../prototype/internal/names/resolver.go#L156)

The DHT can query eight unseen contacts per round across eight rounds, with three calls in flight. That gives **zero to 64 distinct remote attempts**. Failed calls count. All rounds share one routing table. The scheduler reads `dht.K` for its width. Changing the separate `names.QueryNodes = 8` declaration alone has no effect. [Round scheduler](../prototype/internal/dht/dht.go#L533) · [QueryNodes](../prototype/internal/names/records.go#L21)

R-H6 reserves the derived capability namespaces and caps the value cards in a reply at 4 MiB, smallest first. Closer-contact cards are additional. The card store caps records per node at 10,000 and keys per author at 18, including up to 16 capabilities. R-H9 gives each DHT call a three-second budget across dial, handshake and RPC. R-H8's cooldown, strike and rotation rules manage the block-sync peer set. DHT buckets have their own admission and retention rules. [Card limits](../prototype/internal/dht/dht.go#L76) · [Value replies](../prototype/internal/dht/dht.go#L246) · [Reserved names](../prototype/internal/dht/dht.go#L425) · [RPC deadline](../prototype/internal/dht/dht.go#L447) · [Block-sync peer eviction](../prototype/internal/p2p/p2p.go#L63)

## Conditional probability of missing the latest record

Let `N` be the eligible population. Exactly `F` nodes become unavailable, chosen uniformly without replacement. Before the outage, the reader's routes cover `d` distinct holders of the newest record. Fix those holders independently of the outage and assume surviving routes still work. The reader has no cached or local copy. Of the `C(N,F)` possible outages, `C(N−d,F−d)` include every holder when `F ≥ d`. Cancelling the factorials gives the following miss probability.

```text
P(miss every current copy | d covered copies) = C(F,d) / C(N,d).
```

If `d=0`, a miss is certain. If `d>F`, it is impossible in this model. The same counting argument applies to the *global* closest set in an ideal random-ID overlay with `n` honest and `A` non-serving identities. Substitute `N=n+A` and `F=A` when labels are independent of distance to the key. An actual iterative lookup samples locally learned contacts. Its publication overlap, bootstrap sources and route dependencies determine whether this formula applies. Concurrency alone supplies no independence.

The experiment fixes eight covered copies and places exactly half the population in an outage, a stress assumption. Each row has 100,000 trials. The final column adds an independent 1% chance that the reader loses every path. With ordinary miss probability `p`, the combined probability is `0.01 + 0.99p`. [Simulation and analytic calculation](../sim/dht_eclipse_a8.py)

| Eligible nodes | Analytic miss | Simulated misses / 100,000 | Analytic miss with shared outage |
|---:|---:|---:|---:|
| 100 | 0.289% | 269 | 1.286% |
| 10,000 | 0.390% | 411 | 1.386% |
| 1,000,000 | 0.391% | 377 | 1.387% |

All three simulated counts fall within 1.2 standard errors of the exact values. At one million nodes, the shared outage raises the modeled miss rate from 0.39% to 1.39%. A publisher that achieved just one covered remote copy instead faces a 50% miss probability under the ordinary half-population outage. The deployment's actual outage distribution and coverage remain unmeasured here.

## How long an old answer can survive

Consider a v0.2 record already admissible when replaced at resolver time `t₀`. Its signed issue time is at most `t₀ + 30 s`. Its expiry is at most 3,600 s after issue, and a reader rejects it at or after `expiry + 30 s`. Thus this particular signed record becomes ineligible **by `t₀ + 3,660 s`**. Earlier rejection is possible. This bound assumes a consistent verifier clock. [Record lifetime check](../prototype/internal/names/records.go#L93)

Before that cutoff, a cold, uncached reader accepting the old record must have missed the newest valid one. Its probability of accepting the old record is therefore **at most** the miss probability under the stated coverage model. A miss can also return no record. After the cutoff, that old record has acceptance probability zero. Recovery still requires a reachable copy of the update. A retained higher sequence or a current on-chain minimum can rule out the old record sooner. A cache hit can defer discovery of an update for the default 60 s, subject to signed expiry. The bridge rechecks freshness before issuing its verified-name header. [Sequence floor](../prototype/internal/names/resolver.go#L308) · [On-chain minimum](../prototype/internal/names/records.go#L142) · [Cache](../prototype/internal/names/resolver.go#L114) · [Bridge](../prototype/internal/web/web.go#L239)

## Parameters and repair

| Honest network size | Admission policy to evaluate | Bucket size / name write and read width / concurrency |
|---:|---|---|
| 100 | Keep the internal testnet at 16 bits | Keep 8 / 8 / 3. Record acknowledged copies and which ones an uncached reader reaches. |
| 10,000 | Trial 20 bits for enrollment timing, then test the documented 24-bit larger-network setting | Trial 10 / 10 / 3. Split the total read width and concurrency between two separately seeded paths. |
| 1,000,000 | Evaluate the same 24-bit setting against slow honest clients | Retain the trial values only if measurements support the freshness target and path independence. |

These trial values assume an illustrative miss budget of 0.1%. With independent failure domains, each unavailable with probability one half, `d` covered domains miss with probability `2⁻ᵈ`. Four domains give 6.25%, eight give 0.391%, and ten give 0.098%. A 1% common outage already exceeds the entire budget. [Sizing model](../sim/dht_eclipse_a8.py)

- **Repair contact expiry.** Remove contacts with expired cards or certificates during selection and before admitting a replacement to a full bucket. Keep live incumbents. For unreachable but unexpired entries, use bounded liveness checks and a replacement cache. The current table sets no finite deadline for replacing a departed entry. [Routing table](../prototype/internal/dht/dht.go#L105)
- **Measure independent coverage.** Record write acknowledgements and compare them with the peers supplying the highest sequence on a cold read in a controlled fleet. Report degraded replication when a publication falls short of its target. For S/Kademlia-style disjoint lookups, bootstrap through separately administered sources, keep separate referral lists, and count shared intermediate peers, terminal replicas and operators. [Shared lookup implementation](../prototype/internal/dht/dht.go#L533)
- **Budget wider reads and writes.** At full occupancy, ten targets add 25% more RPCs per round and two remote write attempts per publication. At concurrency three, the full-round schedule grows from three waves to four. If each call consumes its RPC budget, the nominal network wait grows from 9 s to 12 s. Local verification and multiple rounds add time. Version any change to admission difficulty across participants and check the slow-client enrollment budget before rollout. [Publication loop](../prototype/internal/dht/dht.go#L362) · [Lookup loop](../prototype/internal/dht/dht.go#L533)

## Reproduction

From the repository root, the first command prints both tables' underlying counts, the sampling error, the width calculation and the signed-record window. The gated Go regression uses a fake clock and an in-process DHT handler. One valid card appears before expiry. After expiry the observed contact count was **1**, with **0** required. [Model](../sim/dht_eclipse_a8.py) · Regression (omitted from the public snapshot)

```sh
python3 -I -B sim/dht_eclipse_a8.py
cd prototype
GOMAXPROCS=2 GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off SRN_A8=1 go test -p 1 -parallel 1 -count=1 -run '^TestA8DHTOmitsExpiredContact$' ./internal/attacks
```

Fifteen existing offline tests passed, covering names, cryptography, stale-record expiry, sequence floors across restart and the remote-copy requirement. Full-tree `go vet ./...` passed. The new check skips by default and fails when enabled on the reviewed code. The full Go test suite includes TCP listeners and was excluded from this offline run. [Package checks](../prototype/README.md#L45) · Freshness controls (omitted from the public snapshot) · [Publication control](../prototype/internal/agent/names_publish_test.go#L18)
