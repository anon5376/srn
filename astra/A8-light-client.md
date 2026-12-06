# A8 · What the Names v0.2 bridge can verify

**Treat the chainwork-rate rule as a diagnostic.** A proof authenticates the owner recorded under one header's state root. During a partition the bridge lacks the evidence to say that this is the current owner. The proposed daily error target of $2^{-20}$ for up to 25% adversarial work is unsupported. For a verified snapshot, require the operator pin and a separately administered full validator to identify the same current block. Withhold the verified answer when that evidence is missing.

The review began at `private revision` on 6 December 2026 and incorporates the resolver cache change at `private revision`. The numbers use the production proposal of 120 seconds per block and a 48-hour ASERT half-life. Demo chains and explicitly configured confirmation depths can differ. [Protocol parameters](../spec/protocol-v0.1.md#L413) · [Name defaults and overrides](../prototype/internal/chain/names_v2.go#L98)

## What an eclipsed bridge observes

Let $q$ be the adversary's share of independent, valid Cuckoo-cycle score trials in a classical mining model. The bridge sees the headers its peers deliver, their work, its clock, its checkpoints and a proof for the requested name. A **false opening** disagrees with the state committed by the chosen block. A **stale opening** correctly describes that block, but a newer canonical state has a different owner. A third case is a header that commits to an invalid state. Full nodes execute the transactions and recompute the root. The bridge checks the headers and opens the root they contain. [Header validation](../prototype/internal/chain/chain.go#L209) · [Full-node state validation](../prototype/internal/chain/chain.go#L267) · [Light-client verification](../prototype/internal/chain/light.go#L387)

**Visibility limit.** Consider two histories that give the bridge the same observations up to its decision. In one, the observed block still defines the current owner. In the other, a later ownership change has reached the rest of the network. The security model permits delaying that information. A randomized verifier has the same output distribution in both histories, and a deterministic one gives exactly the same answer. This ambiguity already exists with $q=0$. A probability or waiting time additionally needs assumptions on propagation, ownership changes, the starting checkpoint and when the bridge is queried. The browser also checks the signed record and authenticates the named server before displaying a verified result. [Network threat model](../spec/security.md#L5) · [Finality assumptions](../spec/protocol-v0.1.md#L428) · [Browser contract](../prototype/NAMES-CONTRACT.md#L23)

| Controlled sources | What follows for the current implementation |
| --- | --- |
| None | If the up-to-date honest chain is delivered, a strictly lower-work branch cannot displace it. If delivery is delayed, every source may report a genuine older view. |
| One | A second up-to-date source can supply the heavier honest chain. The reply count records neither agreement on the selected block nor which source validated its state. Exactly two configured sources require both to answer. |
| All except the operator pin | A reachable and synchronized pin can supply its chain. With more than two configured sources, the numerical minimum can be met without the pin. If the pin itself has a delayed view, authenticating its identity still leaves freshness unresolved. |

The connector authenticates each RPC peer against an ID. It lists the operator pin first, filters its ID from configured extras, and deduplicates discovered peers. It retains repeated non-pin IDs among configured extras. `Sync` counts successful calls, including an empty header delta, and returns a total. A proof RPC can serve any stored block requested by hash. It does not assert that the block is the responder's best tip. [Source assembly](../prototype/internal/agent/names_v2.go#L101) · [Source counting](../prototype/internal/chain/light.go#L227) · [Proof RPC](../prototype/internal/node/chainsvc.go#L123)

## What the rate rule measures

The council's **6.7%** is $120/1800=1/15$. At fixed difficulty, with a linear relation between score trials and expected blocks, this is the rate for **one expected block** per 1,800 seconds. A mean interval does not give continuous tip freshness, the probability of a wrong owner, or a minimum required share under ASERT. The resolver requires 69 blocks *after* the active owner's recorded epoch height. A long-established owner already meets that condition in a historic state. A2's race calculation instead counts the inclusion block as confirmation one and assumes immediate common visibility and constant difficulty. Council reasoning (omitted from the public snapshot) · [Epoch check](../prototype/internal/chain/light.go#L439) · [A2, Theorem 6](A2-pow-consensus.md#L170)

**ASERT and credited work.** Write $A=\mathrm{target}+1$, $H$ for the half-life and $\tau$ for target spacing. The next target depends on the parent's schedule error $d=t_{parent}-t_{genesis}-h_{parent}\tau$. The integer retarget approximates $A_0 2^{d/H}$ and clamps $A$ to $[1,2^{256}]$. In the project's vectors, an on-schedule $A_0=2^{252}$ doubles at one half-life of accumulated lateness. At half a half-life the integer multiplier is $92674/65536$ before rounding. The node recalculates from the parent header. Merely waiting between observations leaves a known header's target fixed. [Integer ASERT](../prototype/internal/chain/chain.go#L99) · [Test vectors](../prototype/internal/chain/pow_test.go#L46)

For one independent uniform score at fixed $A$, acceptance has probability $A/2^{256}$ and credits $W(A)=\lfloor 2^{320}/A\rfloor$. Its expected credited work is therefore $2^{64}-(2^{320}\bmod A)/2^{256}$, within one unit of $2^{64}$. This also holds conditionally when the target is chosen from prior headers. Difficulty changes block frequency and the work credited per block. An expectation supplies neither a finite-window tail bound nor evidence that the bridge has seen the other chain. Applying this calculation to real hardware requires a model of valid cycle production and score independence. [Header score check](../prototype/internal/chain/chain.go#L226) · [Integer chainwork](../prototype/internal/chain/pow.go#L253)

**Three different work floors.** Let $E$ be the number of target intervals elapsed since the eligible anchor, rounded down, $W_a$ its block work, and $k=69$. In units of $W_a$, Go compares against $\max(0,\lfloor E/2\rfloor-k)$. Protocol §5c.1 describes $\max(0,(E-k)/2)$. The council describes half the elapsed expected work with no slack. The rows below use times that fall exactly on a target interval. Fractional units denote a fraction of $W_a$. [Go comparison](../prototype/internal/chain/light.go#L303) · [Protocol §5c.1](../spec/protocol-v0.1.md#L232) · Council rule (omitted from the public snapshot)

| Elapsed from anchor | Expected blocks | Go floor | Protocol floor | Council floor |
| --- | ---: | ---: | ---: | ---: |
| 6 hours | 180 | 21 | 55.5 | 90 |
| 24 hours | 720 | 291 | 325.5 | 360 |

Six hours is a minimum anchor age. The code selects the highest eligible on-branch anchor and returns success if it finds none. Restored checkpoints are individual roots, and the ancestor walk stops at a root. All work since the selected anchor counts, including work in a shared prefix. Tip age is measured before fetching the proof. Both age and elapsed work time use miner-supplied header timestamps. Production header validation permits a timestamp up to 120 seconds ahead of the local clock. [Anchor loading](../prototype/internal/chain/light.go#L119) · [Ancestry and rate evaluation](../prototype/internal/chain/light.go#L284) · [Age check and proof retrieval](../prototype/internal/chain/light.go#L394) · [Future-time tolerance](../prototype/internal/chain/chain.go#L383)

## Recommended verification policy

| Parameter | Proposed value | Meaning |
| --- | --- | --- |
| Required observations | Both of 2 configured validators, including the operator pin | Distinct authenticated IDs, administration and network paths. At least one must be honest, fully validating and connected to the canonical chain. |
| Assertion | Same chain ID, height, best block hash and state root | Each validator identifies its **own current fully validated best tip** in a reply bound to a fresh 256-bit lookup challenge. A proof for a named historical block is insufficient. |
| Observation lifetime | 5 seconds from issuing the challenge to using the answer | Proposed local monotonic deadline. On disagreement or timeout, withhold the answer and retry with a fresh challenge. Limit any cached claim to the same deadline. |
| Ownership depth and tip age | 69 blocks for an active epoch, 1,800 seconds maximum header age | Retain the production filters. Carry the agreed block hash and observation time with the ownership result. |
| Work diagnostic | ½ over an anchor at least 6 hours old, with a separate 69-interval slack setting | To match the protocol wording, compare $2\Delta W$ with $\max(0,E-69)W_a$ in integers. Report missing history as unavailable. A good rate cannot authorize a name. |

This changes the trust model. One dishonest required validator can deny service. If at least one of the two is honest and synchronized, and both identify the same block, a valid proof binds the answer to that honest validator's snapshot. This reasoning also holds when every optional discovery source is under common control. An ownership change or reorganization after the observation can change the owner again. The proposed five seconds bounds the age of the observation and needs field measurements for availability.

For a **24-hour current-owner** claim, define three day-wide failure events. The required validators jointly attest an invalid or already stale view ($V$), the agreed snapshot ceases to support the claim by delivery or reuse ($D$), or authentication, binding or verification fails ($C$). A wrong accepted answer implies at least one. Hence $P(\mathrm{wrong\ in\ day})\leq P(V)+P(D)+P(C)$, with all probabilities under the same assumptions on $q$ and network scheduling. Allocating at most $2^{-22}$ to each gives $7.15\times10^{-7}<2^{-20}$. These are **acceptance criteria**. The repository provides no day-wide bounds for the witness and delivery events. Treating two replies as independent would assume away a shared partition.

**Availability cost.** For two healthy validators on the same fork-free chain, assume stationary Poisson block arrivals at one per 120 seconds. If the effective observation times differ by $s$, their tips disagree with probability $1-e^{-s/120}$. The fixed-seed simulation draws the next honest block arrival for 100,000 independent lookups. The preselected tolerance was five binomial standard errors. [Reproducer](../sim/light_eclipse_a8.py)

| Observation gap | Analytic disagreement | Simulated disagreements per 100,000 |
| --- | ---: | ---: |
| 1 second | 0.83% | 870 |
| 5 seconds | 4.08% | 4,134 |
| 15 seconds | 11.75% | 11,786 |

All three matched that tolerance. In the same model, a single scheduled poll finds an honest tip over 1,800 seconds old with probability $e^{-15}=3.06\times10^{-7}$. Across 48 non-overlapping half-hour polls, the exact probability of at least one such result is $1-(1-e^{-15})^{48}=1.47\times10^{-5}$. These numbers measure honest refusal. The daily security target concerns wrong acceptance. Even a zero-failure empirical test would need 3,141,252 independent, representative bridge-days for a one-sided 95% binomial upper limit of $2^{-20}$.

## Sparse Merkle proof soundness and size

Assume a well-formed state, its independently authenticated root, and the requested name's exact bytes. Its 256-bit key selects the path, most significant bit first. Inclusion starts from a tagged hash of the key and encoded leaf. Absence starts from zero. The bitmap describes nonempty siblings from the root downward. The verifier consumes them in reverse, rejects a marked zero sibling and requires exact consumption. At each level the key bit fixes left and right. Induction from the leaf gives the names root. One final tagged hash binds that root and the flat-state root to the header. The bridge also checks that the proof names the requested key. [Proof generation and verification](../prototype/internal/chain/smt.go#L94) · [State-root composition](../prototype/internal/chain/state.go#L177) · [Requested-name check](../prototype/internal/chain/light.go#L412)

**Binding argument.** For two conflicting openings at the same trusted root, follow the first difference between their computations. Distinct hash inputs must agree at some digest, or a nonempty leaf or node must hash to the reserved all-zero sentinel. Distinct names that share a tree key require a key-hash collision. The key, leaf, node and outer root have separate domain tags. Length prefixes distinguish the variable fields within the proof-size limit. The leaf binds the owner, policy, expiry, registration, epoch and its height, minimum sequence, action nonce and pending action. The verifier rejects the legacy key fields excluded from those bytes. [Leaf and node encodings](../prototype/internal/chain/smt.go#L29) · [Verifier checks](../prototype/internal/chain/smt.go#L144) · [Length-prefixed SHA3-256](../prototype/internal/pqc/pqc.go#L74)

For a single fixed digest in an ideal classical 256-bit hash model, $Q$ fresh trials hit it with probability at most $Q/2^{256}$. For the binding argument, count *all* distinct relevant construction and verification inputs. The union bound for any collision or any reserved-zero output is $\min(1,Q(Q+1)/2^{257})$. This is a classical random-function estimate. Concrete SHA3 resistance and quantum query security require their own assumptions. [Project cryptographic assumptions](../spec/security.md#L14)

With $m$ nonempty siblings, the raw path occupies $32+32m$ bytes for the bitmap and digests. The sibling subtrees are disjoint, so $m\leq\min(256,n-1)$ for inclusion among $n$ names and $m\leq\min(256,n)$ for absence. The path ceiling is **8,224 bytes**, or 8,256 with the flat root. The name, leaf and serialization are additional. Go hex-encodes each hash. For $m>0$ the compact JSON sibling array alone costs $67m+1$ bytes, up to **17,153**. The verifier caps the re-encoded proof object at 32 KiB, after RPC decoding. The generic RPC line limit is 16 MiB. [Proof format and cap](../prototype/internal/chain/smt.go#L93) · [Hex encoding](../prototype/internal/chain/types.go#L16) · [RPC decoding and line limit](../prototype/internal/netx/netx.go#L383)

With $N$ other independently uniform keys, the expected sibling count is $\sum_{d=0}^{255}(1-(1-2^{-(d+1)})^N)$. Each term is the probability that the opposite subtree at depth $d$ contains any key. At 10,000 and 100 million other keys, the mean raw paths are 468 and 893 bytes. Complete inclusion proofs in the two-name Go fixture measured 3,286 and 3,282 bytes with the owner keys. Its absence proof measured 318 bytes. [Proof fixture](../prototype/internal/chain/names_v2_test.go#L73) · [Size calculations](../sim/light_eclipse_a8.py)

## Changes and regression checks

1. **Carry authenticated source evidence through resolution.** Deduplicate full peer IDs before sync. Return each required validator's fresh best-tip assertion and enforce agreement before accepting the leaf. Use a known activation floor to prevent a previously verified v0.2 installation silently returning to pinned-only mode. Test agreement, two addresses for one ID, a missing pin, and honest tips on either side of a new block. [Connector and fallback](../prototype/internal/agent/names_v2.go#L105) · [Current sync result](../prototype/internal/chain/light.go#L252)
2. **Make the work comparison and checkpoint status explicit.** Use the integer comparison in the parameter table. Check fractional anchor-work boundaries, an absent eligible ancestor, and recovery of the last trusted comparison point after restart. Distinguish first use from checkpoint read, decode or write failure. Surface persistence errors to the caller. The new gated test exercises only local file I/O. [Checkpoint setup](../prototype/internal/chain/light.go#L119) · [Checkpoint writes](../prototype/internal/chain/light.go#L343) · A8 regression (omitted from the public snapshot)
3. **Check freshness at delivery.** The updated resolver caps the cache at record and delegation expiry and rechecks record freshness after lookup. Carry a separate deadline for the header observation through proof retrieval and cache reuse. Use a fake clock to cover a response received just inside and just outside the deadline. Keep the 68/69 active-epoch boundary in the resolver. [Cache expiry](../prototype/internal/names/resolver.go#L112) · [Post-lookup clock](../prototype/internal/names/resolver.go#L163) · [Active epoch check](../prototype/internal/chain/light.go#L450)
4. **Bound proof decoding at the RPC boundary.** Give the proof and its surrounding header/envelope explicit raw byte budgets before decoding large arrays. Keep the 256-sibling check and canonical-size cap. Exercise ordinary inclusion and absence, a pending policy, and both sides of the exact byte budget. [RPC response decoding](../prototype/internal/netx/netx.go#L383) · [Proof verifier](../prototype/internal/chain/smt.go#L144)

### Reproduction

From the repository root, run `python3 -IB sim/light_eclipse_a8.py`. From `prototype/`, use the local Go toolchain and cached modules.

```sh
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOTELEMETRY=off GOMAXPROCS=2
go test -p 2 -count=1 -v ./internal/chain
go test -p 2 -count=1 -v ./internal/names
env SRN_A8=1 go test -p 2 -count=1 -run '^TestA8CheckpointReadError$' -v ./internal/attacks
env SRN_A8=0 go test -p 2 -count=1 -run '^TestA8CheckpointReadError$' -v ./...
go vet -p 2 ./...
```

Go 1.27.1 passed all 25 chain tests, including the ASERT vectors and the Merkle proof fixture. All 17 packages present in the initial compilation check built with the gated regression disabled. Vet and the new Go file's format check passed. All 9 names tests passed after the cache merge, including expiry after a slow lookup. With `SRN_A8=1`, the first-start control passed and the unreadable-checkpoint case **failed**. The directory supplied as the checkpoint file produced an empty error list. The full integration suite opens TCP sockets and was outside this offline run.
