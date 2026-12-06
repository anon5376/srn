# SRN payment safety

**A stable relay opening gets one 256 KiB window across process restarts if its reservation and best voucher survive. SRN cannot promise the same bound against irrevocably settled cash or across every change of funding terms.** The proposed chunk rule also spends the same voucher more than once on paper when conversations share a channel. Allocating each increment once fixes that accounting error. Partitioned lanes can share a deposit and preserve the existing settlement rule. [A1 T4](A1-relay-economics.md#L49) · A7 R1–R2 (omitted from the public snapshot) · [SRN-AP §§5 and 9](../spec/agent-protocol.md#L184)

Payment sources were checked through `private revision`, including the concurrent `private revision` counter fix. The proposed chunk allocation and lane rules below are research designs. Their TLA+ checks use finite parameters. The general arguments state their assumptions separately.

## Quantities and parameters

| Symbol | Unit and meaning | Owning source |
|---|---|---|
| `o` | Commitment to chain ID, channel ID, both parties, deposit, unit, anchor, length and expiry. The channel ID alone identifies the payer and nonce. | [Commitment](../prototype/internal/chain/types.go#L68) · [Channel ID](../prototype/internal/chain/types.go#L156) |
| `D,u,v` | Funded deposit in atoms, atoms per channel unit, highest verifiable cumulative units retained for this opening. `0<u≤D`, `M=⌈D/u⌉`, `0≤v≤M`, `V(v)=min(D,vu)` atoms. | [Open checks](../prototype/internal/chain/state.go#L342) · [MaxUnits](../prototype/internal/chain/state.go#L455) · [Value](../prototype/internal/pay/pay.go#L203) |
| `p,W,H` | Fixed positive atoms/KiB, relay window **262,144 payload bytes**, word maximum `2⁶⁴−1`. Define `C(x)=min(H,⌊1024x/p⌋)`. At zero price monetary exposure is zero. | [Meter conversion](../prototype/internal/relay/relay.go#L62) · [Runtime window](../prototype/internal/agent/runtime.go#L1032) |
| `F,A,R` | Bytes actually forwarded in both directions, bytes already charged to admission, last persisted upper bound. All are totals for one opening. Application retries that forward more payload count again. Reservation look-ahead is **65,536 bytes**. | [Admission](../prototype/internal/relay/relay.go#L129) · [ReserveChunk](../prototype/internal/relay/relay.go#L52) · [Splice](../prototype/internal/relay/relay.go#L309) |
| Queue | **64 bytes per queued cell**, at most **4,096 cells**, **1 MiB** upstream queue budget. These limits govern buffering. Admission bills the payload length in each direction. | [Queue limits](../prototype/internal/relay/relay.go#L217) · [Upstream](../prototype/internal/relay/relay.go#L325) · [Downstream](../prototype/internal/relay/relay.go#L381) |
| Collection | Demo open/claim confirmation count **3**, wallet claim margin **60 blocks**, default consensus safety offset **0**, max verification depth **65,536**. Transaction fees come from an account balance outside the escrow. | [Runtime parameters](../prototype/internal/agent/runtime.go#L32) · [Claim margin](../prototype/internal/agent/runtime.go#L667) · [Consensus defaults](../prototype/cmd/srn/main.go#L242) · [Fee check](../prototype/internal/chain/state.go#L318) |
| `W_j,W_peer,P_j` | Quoted provider credit in **atoms** per conversation, provider credit limit across one payer's conversations, payer's permitted prepayment. `P_j` defaults to zero. Flow-control bytes and chunks are separate limits. | [Quote meter](../spec/agent-protocol.md#L190) · [Peer and flow limits](../spec/agent-protocol.md#L452) |

## Relay and voucher

**V1 — proved, as a claim on specified terms.** Each successful `Accept` advances the best token from `v` to `v'>v` exactly once and returns `v'−v`. The additional face value is `V(v')−V(v)`. For a ten-atom deposit and four-atom units the last unit adds **two atoms**. Under the protocol's hash and signature assumptions, the saved token satisfies the consensus witness checks on that opening. Collection additionally requires an eligible payee transaction, an open escrow, timely inclusion and persistence of its branch. [Payee verification](../prototype/internal/pay/pay.go#L128) · [Claim validation](../prototype/internal/chain/state.go#L471) · [Hash-chain assumptions](A3-crypto.md#L141) · [Checkpoint conditions](A3-crypto.md#L169)

*Proof.* The payee lock orders improvements. It rejects a carry in base plus depth, excessive segment end or depth, and a nonincreasing unit count. Base zero uses the opening anchor. Other segments require a payer checkpoint bound to the chain and opening, or the identical previously verified checkpoint. An incremental hash walk extends a verified prefix, so composing the two walks reaches the same anchor as consensus. A configured save must succeed before the best token changes. The differences telescope to at most `M`, and the value function caps the last unit before a multiplication could exceed the deposit. A first-segment token verifies against the channel ID and the opening's anchor. Reuse of identical anchor material across distinct openings needs its own custody discipline. [Verification and save order](../prototype/internal/pay/pay.go#L138) · [Checkpoint binding](../prototype/internal/chain/types.go#L78) · [Hash domain](../prototype/internal/chain/types.go#L160)

**R1 — proved for an opening with retained accounting.** Let `P=C(V(v))`, `K=C(D)` and `L(v)=min(K,P+W)`. For a history `h`, let `G(h)` be the least gross amount ultimately collected by this payee over all allowed continuations, taking zero for a permanently unpaid claim. The irrevocable form requested is `F(h)≤min(K,C(G(h))+W)`. The following bound uses the face of the retained voucher at that prefix.

~~~text
F ≤ L(v)
max(0, F − P) ≤ min(W, K − P)
maximum payload with zero voucher = min(262144, floor(1024·D/p)) bytes
~~~

The premises are a fixed tariff, one relay authority for the opening, a voucher balance dedicated to that service, and retained upper bounds for usage after recovery. The final equality assumes a willing receiver, sufficiently small records and enough time to deliver them. For `D=10,p=3,u=4,v=2`, `K=3413` bytes and `P=2730`, leaving at most **683** additional unpaid bytes. [Conversion and cap](../prototype/internal/relay/relay.go#L66) · A7 arithmetic (omitted from the public snapshot)

*Induction.* Begin with `F=A=R=0`. More generally at recovery begin with `F≤A=R≤L(v)`. A credited unit increment can only increase the limit. The two forwarders share the admission lock. For a proposed length `n`, the two checked additions establish the mathematical value of `A+n`, or reject immediately on either carry. A successful admission requires `A+n≤L`. When `A+n>R`, it first records `R'=min(L,A+n+65536)`. The word ceiling in the look-ahead calculation preserves this minimum. A failed save leaves the admission uncommitted. Once admitted, each network write can deliver at most the bytes charged for it, so `F≤A≤R≤L`. In-flight admissions already consume their allowance. The proof includes the last representable byte and both possible directions of the next record. [Checked addition](../prototype/internal/relay/relay.go#L129) · [Word-boundary regression](../prototype/internal/relay/relay_test.go#L80)

Circuit handoff stores the counters before releasing the active channel slot. On a cold start the relay initially charges the whole retained reservation and takes paid units from the recovered best voucher. A crash between reserving, admitting and writing can consume unused capacity. A token saved before its meter credit can only leave the running meter behind the saved face. When the opening and records survive, neither event extends credit. A memory-only process refuses an opening already payable at its observed startup height. Its missing voucher has no disk recovery path. A price change between runs also needs an agreed valuation rule since the opening commitment does not bind the relay tariff. [Handoff](../prototype/internal/agent/runtime.go#L1044) · [Recovery](../prototype/internal/agent/runtime.go#L1107) · [Fresh-node recovery fixture](../prototype/internal/agent/payee_a7_test.go#L249)

**R2 — counterexample for a returning opening.** A disk record carries `o` and `R`, but its only filename key is the channel ID. For two alternative funded terms `a,b` of the same ID on different branches, writing the record for `b` maps both histories “`a` previously used its whole free window” and “`a` was never served” to the same recoverable state. Take `K≥W>0`, `v_a=0` and the same record for `b` in both histories. Recovery for `a` returns zero usage in both. Any positive service it permits from that state makes `F_a>W` in the first history. This is a per-opening failure even if every rename survives. The payee's token archive preserves different information. The TLC storage test finds that a second opening's record fails to preserve the first receipt. [Reservation filename and write](../prototype/internal/agent/runtime.go#L1078) · [Recovery predicate](../prototype/internal/agent/runtime.go#L1124) · [Storage invariant](../formal/payments/RelayMeter.tla#L79)

**R3 — proved for the proposed journal, conditional on durable storage.** Key the monotone reservation by `(cid,o)`, keep entries while their openings can return, and restore that entry or refuse service when its history is unknown. Use one writer per opening, retain its highest voucher, and make file contents and directory updates durable before acknowledgment. The R1 induction then applies independently to every `o` through arbitrary term changes and process restarts. The journal preserves each opening's induction hypothesis. Two mutually exclusive funded openings still receive separate allowances. A lifetime bound for the channel ID across those branches would require common debt accounting or a finality assumption. The current reservation and voucher writers both return after write and rename. A filesystem crash model that may roll back a rename admits loss of an acknowledged record. Power-cut behavior on the host filesystem is **unchecked**. [Usage writer](../prototype/internal/agent/runtime.go#L1090) · [Voucher writer](../prototype/internal/agent/runtime.go#L1207) · [Journal model](../formal/payments/RelayJournal.cfg)

**P1 — counterexample to irrevocable cash and unconditional payee income.** In the finite relay example `D=5,u=2,p=1024,W=2`, accept a one-unit voucher and deliver three bytes before any claim is included. The gross voucher covers two bytes. Posted cash is zero, so the three bytes exceed the cash-based bound of two. The independent Go check opens a funded channel and accepts an ordinary 100-atom voucher. At that point the ledger shows **0 posted** against **98 due on settlement**. If the opening is excluded from the final branch or the payee stays offline through its deadline, the continuation collects zero. Thus `G(h)=0` is possible even with `V(v)>0`. Unvouchered work inside the agreed window can also go unpaid. [Cash-prefix model](../formal/payments/RelayCashPrefix.cfg) · Gated funded-channel check (omitted from the public snapshot) · [Settlement posting](../prototype/internal/chain/state.go#L411)

Claim retry helps while the watcher is running, the terms match and the claim remains timely. Its registration can outlive a watcher that exited on supersession. A claim already marked done also returns immediately on another call for the same opening, so recovery from a later reversal of that claim needs fresh reconciliation. Startup recovery enumerates top-level token files, so a voucher held only in the archive lacks automatic discovery until another path loads that opening. The policy comparison also forms `height + ClaimMargin` in a word. At the word maximum its mathematical sum wraps to 59 for the demo margin, so a full-range deadline proof needs a checked comparison. Conditional payee income requires a funded claim fee, a recoverable best witness, an eligible suite, a live claimant, a surviving opening and inclusion before expiry. Three confirmations alone give no deterministic finality under arbitrary reorgs. [Watcher registration and exits](../prototype/internal/agent/runtime.go#L676) · [Claim completion state](../prototype/internal/agent/runtime.go#L760) · [Wallet cutoff](../prototype/internal/agent/runtime.go#L783) · [Archive restore](../prototype/internal/agent/runtime.go#L606) · [Startup enumeration](../prototype/internal/agent/runtime.go#L1254) · [Earlier deadline theorem](A3-crypto.md#L207)

## Quoted chunks

**C1 — proved for one dedicated balance, counterexample for the literal shared-channel rule.** For conversation `j`, let `q_j` be the highest committed *unique* prefix charge under its signed quote. The price is `min(maxTotal,fixed+i·perChunk+⌈bytes_i/1024⌉·perKiB)`, in atoms, where `bytes_i` is the total quoted payload through chunk `i`. With an initially unspent, dedicated collectible balance, a serialized check of the next prefix gives `q_j≤V(v)+W_j` by induction. The starting fixed charge must also pass. This bounds the quoted charge. A flat rate or a price cap can give further bytes zero marginal cost, so byte volume needs the separate quote and flow limits. [Quote and acceptance](../spec/agent-protocol.md#L147) · [Meter formula](../spec/agent-protocol.md#L190)

For two streams use zero fixed fee, one atom per chunk, a cap of two atoms per stream, `W_1=W_2=1`, and one atom paid on their shared channel. A first validated chunk on stream 1 earns that atom. Each stream's literal guard then permits its prefix charge to reach two. The resulting vector `(2,2)` costs four atoms against one paid. Its **three unpaid atoms** exceed even two independent one-atom windows. The proposal names a peer cap but supplies no allocation rule that makes a shared voucher exclusive. A cap on the count of conversations alone cannot establish the monetary cap. [Payer rule and peer claim](../spec/agent-protocol.md#L200) · [Arithmetic countermodel](../formal/payments/ChunkCredit.tla#L49)

**C2 — proved for durable allocation.** On each opening assign every verified gain `V(v')−V(v)` to a pool exactly once. Allocate disjoint atoms from that pool to conversations, with credit `a_j` and `Σa_j≤V(v)`. Define `e_j=max(0,q_j−a_j)`. Admit a new fixed fee or chunk only in an atomic update that establishes `e_j≤W_j` and `Σe_j≤W_peer` for the proposed prefix. Keep outstanding debt for stopped conversations in the peer sum. Then `Σq_j≤V(v)+W_peer≤D+W_peer`. A hard ceiling of `D` on all service requires the additional guard `Σq_j≤D`. Across several funded channels the paid side uses the sum of their distinct assigned balances. [Allocation, reserve and cancellation actions](../formal/payments/ChunkCredit.tla#L19)

*Proof.* Allocating from the unused balance preserves the sum bound and decreases or preserves each affected exposure. Only a reservation increases a prefix charge, and it tests both bounds on the proposed state. Cancellation freezes the prefix and retains its debt. Resumption uses a durable record bound to `(opening, quote, conversation, sequence, chunk head)`. A verified duplicate uses the same committed prefix, a conflicting or unverifiable prefix ends the stream, and further distinct output must reserve its new charge before sending. Crashes may discard work after reservation. They preserve the bound when the reservations, allocations and best witness survive together, or the provider refuses to resume. Cancellation of a call tree applies this proof independently at each provider and payer pair. Transitively incurred generation costs have no bound from the root's voucher alone. [Resume and chunk identity](../spec/agent-protocol.md#L168) · [Cancellation](../spec/agent-protocol.md#L221) · [Model invariants](../formal/payments/ChunkCredit.tla#L42)

Rounding matters on the payer side. The requested depth is `⌈q/u⌉` on an unused channel. For `q≤D` its face can exceed `q` by up to `u−1` atoms. A quote capped at one atom on a channel with `u=2,D=2` cannot both collect its full charge and respect that cap. Check the actual incremental face against the budget, prepayment allowance and quote before releasing a token. Choose an attainable denomination or decline the quote. A fixed fee collected before delivery also consumes the prepayment allowance unless acceptance itself earns that fee. [Payment at ACCEPT](../spec/agent-protocol.md#L155) · [Payer budget](../spec/agent-protocol.md#L200)

## Parallel spending on one opening

**L1 — proved for disjoint lane budgets, per canonical history.** Keep one payer, one payee and one terminal settlement. At open, validate a canonical ordered partition `0=b_0<b_1<…<b_L=M` of the global unit indices. Lane `i` has width `m_i=b_i−b[i−1]` and atom budget `d_i=V(b_i)−V(b[i−1])`. Its cumulative depth `k_i≤m_i` spends `x_i=min(k_i u,d_i)`. Only the last global unit can be partial. Thus `x_i≤d_i` and `X=Σx_i≤Σd_i=D` for every interleaving. One lane cannot consume another's unused budget. [Parallel delegates proposal](../spec/agent-protocol.md#L352) · [Executable budget definition](../formal/payments/LaneSettlement.tla#L10)

Commit independent hash chains. Derive a public context from chain ID, channel ID, parties, deposit, unit, expiry, ordered partition, version and an opening salt. Include that context, lane index and position in each hash step. It can be built before the anchors exist. Commit the ordered, indexed leaves containing each width and anchor in the opening's Merkle root. Validate the complete partition at open. A claim verifies positional membership and each witness against the committed descriptor. Require unique, canonically ordered lane indices and checked or wide arithmetic. Omitted lanes have depth zero. The first version uses fixed-length chains. Opens must fit the maximum individual depth, total verification-work budget and worst-case serialized claim size, so every best vector fits in one claim. Delegation releases a bounded preimage and retains the payer's signing authority. These wire and consensus rules are proposed. [Existing hash-chain and checkpoint domains](../prototype/internal/chain/types.go#L53) · [Existing depth check](../prototype/internal/chain/state.go#L485)

The payee durably stores each maximum depth under `(o,i)`. Its earned increment is `x_i(k')−x_i(k)`. Repeated or lower witnesses add zero. With independently generated lane secrets, positional membership and domain-separated hashes bind each proof to its lane under the hash assumptions. A payer that discloses two lane secrets has authorized both budgets. Even then the partition caps their sum. Freeze all lanes before the honest payee signs a single vector of the saved maxima. Only the named payee can claim, and the first valid claim or refund consumes the whole escrow. Consensus can validate an older genuine vector from that payee. Paying every earned lane therefore also needs the honest snapshot and the P1 collection assumptions. On any branch, two terminal payouts would require the second one to consume an already closed escrow. Replacing that branch rolls back its ledger entries. [Claim and refund guards](../prototype/internal/chain/state.go#L362) · [Payee authorization](../prototype/internal/chain/state.go#L476) · [Freeze and terminal transitions](../formal/payments/LaneSettlement.tla#L43)

**L2 — proved for the existing rounding rule applied once.** Let `α` and `β` be issuance and burn rates as fractions, `0≤α<β≤1`. Define `I(X)=⌊αX⌋`, `J(X)=⌈(β−α)X⌉`, gross burn `B(X)=I(X)+J(X)`, and total payee credit `N(X)=X−J(X)`. Since adding an integer commutes with the ceiling, `B(X)=⌈⌊αX⌋+(β−α)X⌉≤⌈βX⌉≤X`. This also explains why the implementation's protective cap leaves the result intact. For a deterministic lane breakdown in lane-index order set `S_i=Σ(j≤i) x_j`, `s_i=N(S_i)−N(S[i−1])`. Since `J` increases by at most one per atom, `0≤s_i≤x_i`. The shares telescope to `N(X)`, independent of arrival order. They are assigned at close. The single named payee earns the aggregate net credit, which is monotone in `X`. With a claim refund of `D−X`,

~~~text
Σ lane payouts + refund + gross burn = N(X) + (D − X) + B(X) = D + I(X).
~~~

Before close include the locked deposit on the left. On expiry without a claim the refund is `D` and the other terminal amounts are zero. Separately rounding each lane changes the rule. For `D=125,u=10`, widths `(7,6)` and depths `(5,6)`, gross lane spends are `(50,55)`. At the reference 3%/1% rates the payout shares are **49 and 53**, the refund **20**, burn **4** and issuance **1**. Both sides equal **126 atoms**. Fees are accounted separately. [Production settlement split](../prototype/internal/chain/state.go#L513) · [Escrow postings](../prototype/internal/chain/state.go#L411) · [Per-lane settlement properties](../formal/payments/LaneSettlement.tla#L84)

## Verification on 6 December 2026

TLC 2.19 from the local v1.7.4 jar ran breadth-first with one worker. Counts below are distinct states. A run stopped by a failed invariant is a counterexample search, so its count is a prefix of the state graph. [Relay model](../formal/payments/RelayMeter.tla) · [Chunk model](../formal/payments/ChunkCredit.tla) · [Lane model](../formal/payments/LaneSettlement.tla)

| TLC configuration | What the run checked | States | Result |
|---|---|---:|---|
| [RelayStable](../formal/payments/RelayStable.cfg) | Current one-slot accounting, one opening, word ceiling 7 reachable, partial last unit | 1,431 | Passed |
| [RelaySlot](../formal/payments/RelaySlot.cfg) | Whether recording one opening preserves another opening's reservation in the current slot | 6 | Counterexample to OtherReceiptsRetained |
| [RelayCashPrefix](../formal/payments/RelayCashPrefix.cfg) | All forwarding compared with cash posted before the first settlement | 389 | Counterexample to FinalCashWindow |
| [RelayJournal](../formal/payments/RelayJournal.cfg) | Two openings of one ID, separate durable reservations, word ceiling 3 | 6,049 | Passed |
| [ChunkLiteral](../formal/payments/ChunkLiteral.cfg) | Literal shared voucher even with one full credit window allowed per stream | 2 | Counterexample to LiteralQuoteImplication |
| [Chunks](../formal/payments/Chunks.cfg) | Two conversations, one partial unit, a one-atom peer cap and retained cancellation debt | 444 | Passed |
| [Lanes](../formal/payments/Lanes.cfg) | Three lanes, widths (2,1,2), deposit 101, unit 25, every authorized close vector, refund and availability of a full frozen claim | 1,520 | Passed |

The relay model retains each opening's delivered bytes as a history variable. It separates reservation, admission and completion, and permits crashes at each boundary. Openings share one price and deposit in the finite example. Choosing another opening on cold start represents branch changes. The chunk model admits any monotone advance in a quote's cumulative charge up to its cap, which includes flat and stepped prices. The lane model abstracts successful authenticated lane-prefix verification, one accepted branch and representable ledger arithmetic. Its expiry action collapses any interval between the last eligible claim and the first eligible refund. Cryptographic verification, filesystem power loss, network delivery and mining liveness remain assumptions or separate checks. [Relay transitions](../formal/payments/RelayMeter.tla#L22) · [Chunk transitions](../formal/payments/ChunkCredit.tla#L22) · [Lane transitions](../formal/payments/LaneSettlement.tla#L29)

The opt-in Go run returned **exit 1** with **two passing and eight failing subtests**. The first failure below is an observation on a funded, in-memory chain. Six failures inspect the implementation. The last checks the proposal's arithmetic. The passing controls exercise a partial unit with a failed save and all 56 depth pairs for the two-lane settlement example. Gated checks (omitted from the public snapshot)

| Failing subtest under TestA8PaymentSafety | Evidence |
|---|---|
| final_cash_before_claim | A 100-atom accepted voucher, 98 atoms due after burn and issuance, zero posted before claim. |
| reservation_per_opening | The stored record and read path retain one opening per channel ID. |
| power_loss_saveRelayUsage | The usage writer returns at rename without establishing crash durability. |
| power_loss_persistTokens | The voucher writer has the same persistence boundary. |
| recovery_includes_archived_openings | Startup discovery omits archived-only vouchers. |
| watcher_can_rearm | The registration survives the watcher's exit on supersession. |
| policy_height_range | The wallet's height-plus-margin comparison can wrap. |
| literal_shared_quote | Two two-atom prefixes pass the local guard with one paid atom and two one-atom windows. |

The Go module compiled with all test binaries, vet passed, and the new test was skipped with its gate off. The chain and relay package suites passed, including the real admission check at the word ceiling. The same-opening recovery test also passed. It constructs two node objects over one data directory in one OS process. The pay package compiled and contains benchmarks. Network integration tests were outside this offline run. [Project test entry point](../prototype/README.md#L48) · [Restart check](../prototype/internal/agent/payee_a7_test.go#L249) · [Boundary regression](../prototype/internal/relay/relay_test.go#L80)

Reproduce the models from the checkout root. The three counterexample configurations return TLC exit 12. The other four return zero.

~~~sh
jar="$PWD/formal/tools/tla2tools.jar"
work=$(mktemp -d)
cp formal/payments/*.tla formal/payments/*.cfg "$work/"
mkdir -p "$work/jvm/.tlaplus"
echo NO_STATISTICS > "$work/jvm/.tlaplus/esc.txt"
cd "$work"
check_model() {
  java \
    -Duser.home="$work/jvm" -XX:ActiveProcessorCount=2 -XX:+UseSerialGC -Xmx256m \
    -cp "$jar" tlc2.TLC -workers 1 -config "$2.cfg" -metadir "$work/states-$2" "$1.tla"
}
check_model RelayMeter RelayStable
check_model RelayMeter RelayJournal
check_model ChunkCredit Chunks
check_model LaneSettlement Lanes
check_model RelayMeter RelaySlot
check_model RelayMeter RelayCashPrefix
check_model ChunkCredit ChunkLiteral
~~~

Reproduce the Go evidence from the prototype directory.

~~~sh
export GOMAXPROCS=2 GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
go test -p 2 -parallel 1 ./... -run '^$'
go vet -p 2 ./...
go test -p 2 -parallel 1 ./internal/chain ./internal/pay ./internal/relay -count=1
go test -p 2 -parallel 1 ./internal/agent -run '^TestA7RelayUsageSurvivesRestart$' -count=1
env SRN_A8=0 go test -p 2 ./internal/attacks -run '^TestA8PaymentSafety$' -count=1 -v
env SRN_A8=1 go test -p 2 ./internal/attacks -run '^TestA8PaymentSafety$' -count=1 -v
~~~
