# Quantum mining and difficulty recovery in SRN

**The original quantum-fairness requirement fails in the oracle model.** A quantum miner can amplify the chance that a graph search returns a winning cycle. The project has no verified estimate of how many seconds, joules or dollars that saves on SRN. For a private network of 1–20 miners, I recommend **120-second spacing and a one-hour ASERT half-life**, conditional on sufficient capacity with just one miner. The classical model recovers to within 20% of the target interval about 2.2 hours after a tenfold gain and 5.5 hours after a tenfold loss. The first block after that loss still takes 20 minutes on average. The genesis CLI currently pairs 120-second spacing with an unstable default half-life. [Protocol §§7, 9](../spec/protocol-v0.1.md) · [Genesis defaults](../prototype/cmd/srn/main.go#L201) · [Simulation](../sim/asert_a8.py)

## What can a quantum miner accelerate?

Let $A=U+1$ be the number of accepted 256-bit scores at target $U$, and $a=A/2^{256}$. For each header and nonce, SHAKE256 derives a public AES-256 key. Encrypting counter $i$ gives both endpoints of edge $i$. There are $N=2^e$ edges and $N$ vertices on each side. A proof contains $L$ strictly increasing edge indices forming a single cycle. The independent-score model treats the domain-separated SHA3-256 score of the header, nonce and indices as uniform. The Go miner stops on the first passing cycle it finds. [Edge generation and solver](../prototype/internal/chain/pow.go#L26) · [Cycle check and score](../prototype/internal/chain/pow.go#L181) · [Mining loop](../prototype/internal/chain/chain.go#L597) · [Hash and KDF](../prototype/internal/pqc/pqc.go#L90)

| Search and comparison unit | Classical cost | Coherent quantum cost | What follows |
|---|---:|---:|---|
| Hashcash, per independent score | $1/a$ evaluations on average | $\Theta(1/\sqrt a)$ black-box hash queries for constant success | Quantum/classical query ratio $\Theta(\sqrt a)$. |
| SRN, per graph processed by a specified solver | $1/p$ graphs on average | $O(1/\sqrt p)$ reversible graph predicates for constant success | Quantum/classical cost ratio $O((c_Q/c_C)\sqrt p)$ for this comparison. |
| Best end-to-end miner on SRN's public AES graphs | Unknown optimum | Unknown optimum | No verified numerical hardware ratio or fairness threshold. |

Here $c_C$ is the cost of processing one graph with the chosen classical solver. $c_Q$ includes preparing the key, finding and marking an accepted witness, reversing the computation, and reflecting the search state. Both costs must use the same physical unit for a hardware comparison. If the solver returns $K$ distinct cycles, its winning-graph probability is $p=1-\mathbb E[(1-a)^K]$. For complete enumeration in the ideal independent-edge, fixed-$L$ limit, $K$ tends to Poisson with mean $1/L$, giving $p\approx1-e^{-a/L}$. The Go forest solver can return a subset. Its own yield belongs in a comparison of implementations. [A2, Theorems 1, 3 and 4](A2-pow-consensus.md) · Independent checks of cycle counts (omitted from the public snapshot)

**Derivation.** Prepare a uniform superposition of fresh attempts, with enough template or nonce entropy for marked inputs to exist. Write $\theta=\arcsin\sqrt p$. After $j$ amplitude-amplification iterations the success probability is $\sin^2((2j+1)\theta)$. Thus $j\sim\pi/(4\sqrt p)$ gives near-unit success for small known $p$. At A2's proposed $(e,L)=(29,42)$ and $a=1/16$, its Poisson estimate gives 672.5 classical graph attempts per win. The same idealized predicate gives about 99.99% success in 20 coherent iterations. Ignoring setup and readout, the break-even cost per coherent iteration is about 34 classical graph attempts. Measuring it would require a reversible solver. Rivals can end a run early, and a 120-second mean interval gives no hard deadline. In A2's exponential-rival model, a batch of duration $w$ survives with probability $e^{-\lambda w}$ at rival rate $\lambda$. [A2, §§1–2, including the race model](A2-pow-consensus.md) · [Brassard et al., §2](https://arxiv.org/abs/quant-ph/0005055) · [Zalka, black-box optimality](https://arxiv.org/abs/quant-ph/9711070)

**The graph search itself has structure.** A coherent implementation can derive the key once per candidate nonce, then reversibly encrypt an indexed counter for each endpoint pair. The direct Go solver streams all $N$ counters and maintains mutable arrays for trimming and forest walks. The CTR buffer alone is $16N$ bytes, or 8 GiB at $e=29$. A coherent translation must pay for reversible AES, address routing, storage, uncomputation and circuit depth. A quantum random-access memory (QRAM) assumption can make a lookup cheap in a query model. Hardware still pays for that memory. A different algorithm can recompute edges or keep a smaller table. The Go arrays establish the space usage of this implementation. A universal space lower bound for SRN remains open. The AES key is public. [Actual buffers](../prototype/internal/chain/pow.go#L43) · [A2, space accounting](A2-pow-consensus.md)

| Inner problem | Endpoint-query result | Applicability |
|---|---|---|
| Element distinctness | A quantum walk finds a duplicate among $N$ values in $O(N^{2/3})$ queries. | A shared endpoint supplies only one of the incidences required by an $L$-cycle. This exponent cannot be substituted for SRN's mining cost. |
| A fixed $L$-element subset of a list with a checkable property | Childs–Eisenberg gives $O(N^{L/(L+1)})$ list queries. | A sorted subset can be checked for one cycle using its endpoints. Coherent subset storage and checking all candidate relationships carry computational cost. |
| Unfiltered fixed-length cycles in a bounded-degree edge list | A2 records Gilani et al., Theorem 8, with query exponent $\kappa=3/4-1/(2^{L+2}-4)$ up to $o(1)$ in the exponent. | This is the strongest inner bound located in the offline record. Its model has $\Theta(N)$ vertices and maximum degree $O(\log N/\log\log N)$. Its worst-case lower bound leaves the AES distribution open. |

A conditional composition makes the distinction precise. Suppose a bounded-time coherent witness finder uses $Q_L(N)$ endpoint queries and returns one verified cycle on fraction $s$ of fresh attempts. Choose the cycle independently of its score. Its marked success is then $sa$. Amplitude amplification gives $O((Q_L(N)+L)/\sqrt{sa})$ endpoint queries and $O(1/\sqrt{sa})$ score checks. The $L$ term allows verification of the output. An eager classical **one-witness** baseline that reads all $N$ edges and has the same $s$ uses $N/(sa)$ endpoint evaluations on average. The endpoint-query ratio is therefore $O((Q_L(N)+L)\sqrt{sa}/N)$. Applying the sharper edge-list exponent requires its graph promise, a witness-producing implementation, and a success rate on SRN's keyed graph distribution. Marking one returned cycle can miss another passing cycle on the same graph. The ratio compares explicit strategies. Optimal end-to-end depth on SRN remains open. [A2, §2 and source locators](A2-pow-consensus.md) · [Childs and Eisenberg](https://arxiv.org/abs/quant-ph/0311038) · [Gilani et al., Theorem 8](https://doi.org/10.4230/LIPIcs.ICALP.2026.97)

**Design consequence.** Retain the graph witness for cheap verification if that property matters. Size the graph against measured slow-miner capacity, keep the outer score filter as loose as the required adjustment headroom allows, and publish the cost metric before claiming a bound. Larger graphs or longer keys cannot remove amplitude amplification. If equal computational opportunity against quantum miners is indispensable, the project needs a different consensus assumption. An authenticated post-quantum committee, for example, shifts the security question to committee admission and independence. [A2, §1](A2-pow-consensus.md) · [Survey, §5](../survey/prior-art.md#L1269)

## How ASERT responds to a rate change

Let $\tau$ be block spacing, $H$ the half-life, $t_i$ the timestamp of the parent at height $i$, and $\delta_i=t_i-t_0-i\tau$. Away from clamps and rounding, the next acceptance count is $A_1 2^{\delta_i/H}$. The child inherits its target from its parent. The Go rule truncates the signed exponent to a 16-bit fractional grid, evaluates the cubic, floors the acceptance count and clamps it to $[1,2^{256}]$. Each valid block adds $\lfloor2^{320}/A\rfloor$ chainwork. [NextTarget and ASERT](../prototype/internal/chain/chain.go#L92) · [Chainwork](../prototype/internal/chain/pow.go#L255)

Use $D=A_1/A$ for relative difficulty and $r$ for the rate of independent cycle-score opportunities relative to the pre-shock network. Start at equilibrium, $D=1$. With honest discovery-time stamps, classical Poisson opportunities and fixed $r>0$, the conditional mean wait is $\tau D/r$. This model is exact for Poisson score opportunities. Graphs that return several scores at once follow the winning-graph law above. Rates, relay delays and graph-search times on a real fleet require measurement.

**Continuous response.** Replacing random block arrivals with their instantaneous mean gives $d\delta/dt=1-r/D$. Differentiate $D=2^{-\delta/H}$ to obtain

$$
\frac{dD}{dt}=\frac{\ln2}{H}(r-D),\qquad
D(t)=r+(D(0)-r)2^{-t/H}.
$$

Thus the remaining *absolute difficulty error* halves in $H$ wall-clock time. The next mean interval in units of $\tau$ is $1+(1/r-1)2^{-t/H}$ for a step from equilibrium. Entering a $\pm20\%$ interval band takes $H\log_2(|1/r-1|/0.2)$ when the initial value is outside it. The tenfold loss takes longer than the tenfold gain because the initial interval errors are $9\tau$ and $0.9\tau$ respectively.

**Block-by-block response.** Put $x_i=\ln(r/D_i)$ for the *next* interval, and $k=\tau\ln2/H$. At fixed rate, with unit-mean exponential $E_i$, the ideal event recurrence is

$$
\Delta_i=\tau E_i e^{-x_i},\qquad
x_{i+1}=x_i+k(E_i e^{-x_i}-1).
$$

Substituting $E_i=1$ gives a deterministic mean-wait path. Its fixed point has derivative $1-k$. The linearized fixed point attracts for $0<k<2$, with alternating errors for $1<k<2$. At $k>2$ a small disturbance grows locally. This is a local result, and the nonlinear stochastic mean need not follow the deterministic path. At the proposed settings $k=0.0231$. For either tenfold step the deterministic map is increasing throughout the interval between the initial and equilibrium $x$, and the update points toward equilibrium. It therefore approaches equilibrium monotonically there. Individual random paths can overshoot. Linearizing with additive block noise gives the approximate stationary block-sampled standard deviation $\sqrt{k/(2-k)}$ for $\log D$. It measures target variability. Individual block waits retain exponential variability.

**If quantum capacity dominates.** A2's unopposed, optimally timed search has an idealized win rate proportional to $a^{1/2}$. More generally, under a smooth rate law $rD^{-\beta}/\tau$, differentiating $Y=D^\beta$ gives $dY/dt=(\beta\ln2/H)(r-Y)$. The effective interval half-life becomes $H/\beta$ and equilibrium difficulty becomes $r^{1/\beta}$. For $\beta=1/2$ this doubles the interval-response half-life and a tenfold loss requires 100-fold easing. This is a sensitivity calculation. Actual quantum measurement schedules, concurrent tips and propagation do not define a Poisson clock with that exponent. [A2, difficulty and race models](A2-pow-consensus.md) · [Sattath, as recorded in the survey](../survey/prior-art.md#L1337)

## Simulation against the implemented target rule

The simulator uses integer millisecond header stamps and integer acceptance counts, retaining the last target across rate changes and idle periods. It samples at fixed **wall-clock** times, including paths that have found no block. All means below use the fixed seed 82026 and its four successive scenario seeds. Each permanent shock uses 1,024 independent paths. The model stamps a block at discovery. The node stamps a template when built and normally refreshes after about three seconds, polling every 16 nonces. Slow graph generation can extend that age. [Simulator](../sim/asert_a8.py) · [Template construction](../prototype/internal/chain/chain.go#L556) · [Node miner](../prototype/internal/node/chainsvc.go#L154)

| Permanent change | First wait, theory / simulation | Hours to ±20%, continuous / integer mean-wait path | Next mean interval at the continuous deadline, in spacings | 10th–90th percentiles across paths |
|---|---:|---:|---:|---:|
| 10× gain | 12 s / 12.3 s | 2.170 / 2.162 | 0.808 | 0.705–0.921 |
| 10× loss | 1,200 s / 1,252 s | 5.492 / 5.465 | 1.197 | 1.028–1.366 |

**Figure 1.** Bars show the event simulation after a tenfold loss. The line shows the continuous prediction. The first hour makes the cost of waiting for the next retarget visible. The simulated mean interval is then 6.67 spacings, versus 5.50 in the continuous model. The script prints this figure and the numerical series for both shocks.

~~~mermaid
xychart-beta
    title "After a 90% loss of mining capacity"
    x-axis "Hours since loss" [0, 1, 2, 3, 4, 5, 6, 7]
    y-axis "Next mean interval / 120 seconds" 0 --> 10
    bar [10.000, 6.668, 3.530, 2.168, 1.561, 1.283, 1.138, 1.076]
    line [10.000, 5.500, 3.250, 2.125, 1.562, 1.281, 1.141, 1.070]
~~~

- **Miners switching on and off.** Alternate rates 10 and 1 every $H$. In the continuous model one phase maps $D$ to $(D+r)/2$. The periodic high- and low-phase endpoints are exactly 7 and 4. The integer event simulation gave **7.09 and 4.51** across 128 paths, sampling the final four of 12 cycles. The low endpoint missed the predeclared 10% tolerance by reaching **12.8% above** the prediction. The last block was 11.0 minutes old on average there. Removing just the factor $2^{\mathrm{age}/H}$ from each held difficulty yielded a mean of 3.94. That diagnostic accounts for most of the difference and leaves the actual low-phase difficulty at 4.51.
- **All miners offline.** During a two-hour outage starting at equilibrium, no blocks arrived and the target held. With the baseline fleet restored, the first wait averaged 123 s, with a 366 s 95th percentile. The *following* target averaged 4.00 times the initial acceptance count. A permanent tenfold loss instead gives a theoretical 95th-percentile first wait of $-\ln(0.05)\,10\tau$, about 60 minutes at this spacing. Half-life tuning cannot shorten that first wait.
- **Stationary noise.** Over 40,000 blocks after a 1,000-block warm-up, the measured standard deviation of $\log D$ was 0.1068. The linear prediction was 0.1081. Integer parity passed on 52 Go/Python cases covering both signs, radix boundaries, tiny anchors and both clamps. The largest fractional-cubic relative error over all 65,536 grid points was 0.00011730 before exponent truncation and final flooring. [Simulation and parity checks](../sim/asert_a8.py) · Gated Go tests (omitted from the public snapshot)

## Clocks, chainwork and equal-work tips

For an observer with clock $w$, the header must have $t_\text{parent}<t_\text{child}\le w+F$, where $F=\min(120\text{ s},\lfloor H/4\rfloor)$ in integer milliseconds. There is **no median-time-past rule**. A parent stamped $s$ later than a same-height reference increases its child's ideal acceptance by $2^{s/H}$. Relative to an accurate observer at receipt, the maximum forward factor is $2^{F/H}$. It is 1.02337 at the proposed settings and at most $2^{1/4}\approx1.18921$ across positive half-lives. Different observer clocks add their skew. This bound compares the same height and receipt time. A long real interval can cause a much larger legitimate ease. The anchor prevents multiplying this clock offset once per block. [Shared full/light header check](../prototype/internal/chain/chain.go#L205) · [Future tolerance](../prototype/internal/chain/chain.go#L383)

Strict growth gives $t_i\ge t_0+i$ milliseconds along a valid branch. There is no height-independent lower bound relative to wall time. The shortest valid timestamp increment bounds each ideal *hardening* factor by $2^{(\tau-1\,\mathrm{ms})/H}$. For the integer rule, the measured cubic error and one exponent-grid step put the pre-floor relative deviation from the ideal below 0.00013. Near $A=1$, rounding by one count can dominate that relative estimate. Exact validation always uses the integer rule. Adding a median of prior timestamps below the already-strict parent bound would leave this past-time property intact.

At a fixed classical cycle-score rate, block frequency scales with $A$ while work per block scales with $1/A$. Easier blocks therefore carry less work. The floor changes each work value by less than one unit, a relative error below $2^{-64}$. This cancellation is an expectation under the rate model. It does not establish fair revenue under changing timestamps, delayed announcements or quantum schedules. [Work](../prototype/internal/chain/pow.go#L255) · [Fork selection](../prototype/internal/chain/chain.go#L280)

**Two-way and multiway ties differ.** A full node flips a fair coin when a new valid block ties its current best work. In a two-branch tie seen by all miners, equal choices give an expected $\gamma=1/2$ for the fraction of outside work extending either branch. The classical Eyal–Sirer strategy exceeds its honest revenue share above $(1-\gamma)/(3-2\gamma)=1/4$ under fixed equal rewards, Poisson discoveries and their propagation model. This is a strategy-specific threshold. With heterogeneous propagation, unequal fees, transient branch targets or synchronized quantum measurements, an SRN threshold is open. Miner count alone gives no bound on the largest operator's accepted-work share. [A2, selfish mining](A2-pow-consensus.md) · [Eyal and Sirer, §§4 and 6](https://arxiv.org/abs/1311.0243)

For three distinct equal-work arrivals before any extension, branch three is chosen with probability $1/2$. The first two each survive with probability $1/4$. A2 calls for uniform selection among all known maximal tips, which would give $1/3$ each. The current code stops on a duplicate before its tie comparison. A repair can track the number of distinct tips at the current maximal work and select the $j$-th newcomer with probability $1/j$, resetting the count on a new maximum. Induction gives equal weight to all $j$. A8's static test identifies the current pairwise expression. A changed implementation needs a behavioral check of the new distribution. [Full-node implementation](../prototype/internal/chain/chain.go#L254) · [A2, fork-choice rule](A2-pow-consensus.md#L164)

## Small-network parameters

My design objectives are a deterministic tenfold-loss recovery to the 20% interval band within six hours, steady block-sampled $\mathrm{SD}(\log D)\le0.12$, and an ideal positive clock-bias factor below 1.025. The first two objectives refer to classical operation at an interior target. Six hours is a recovery objective for the underlying mean. A particular chain can take longer.

| Half-life at 120 s spacing | Linear SD of log difficulty | Gain recovery, h | Loss recovery, h | Forward clock factor |
|---|---:|---:|---:|---:|
| 30 min | 0.154 | 1.08 | 2.75 | 1.04729 |
| **60 min** | **0.108** | **2.17** | **5.49** | **1.02337** |
| 120 min | 0.076 | 4.34 | 10.98 | 1.01162 |
| 48 h, published production candidate | 0.016 | 104.16 | 263.61 | 1.00048 |

| Setting for a new private chain | Recommendation and basis |
|---|---|
| Block spacing and clocks | Use $\tau=120{,}000$ ms, $H=3{,}600{,}000$ ms and the implemented $F=120{,}000$ ms. Verify the resulting genesis parameters before boot. At 120 s a propagation delay of 2.42 s gives about 2% probability of another discovery in that delay under a Poisson clock. Measure propagation across the intended nodes. |
| Graph | Start the private experiment with the CLI's $e=15,L=12$. Keep the graph fixed within a chain. Price larger profiles on the slowest participant before choosing them. The published $e=29,L=42$ candidate and A2's $e=16,L=12$ laptop measurement are distinct profiles. |
| Initial score fraction | Measure the fleet's usable cycle scores/s $C$ and set $a_\text{eq}\approx1/(C\tau)$ at its starting rate. Verify with observed winning graphs/s if several cycles share a nonce. At a 20-miner peak with equal rates, aim for $a_{20}\le1/32$, giving at least 32-fold easing headroom for a 20-fold loss. The simulator uses $1/32$ as a normalized fixture. Actual genesis calibration depends on measurements. |
| Feasibility at the floor | At the slowest expected active capacity, require the measured **winning-graph rate at full target** to exceed $1/\tau$. If it falls below, even maximum acceptance cannot meet spacing. An equilibrium at $a=1/16$ followed by a 20-fold loss bottoms out at $1.25\tau$ in the linear score model. H cannot supply missing work. |
| Fork choice and service assumptions | Keep cumulative work and use uniform selection over all known maximal tips if adopting A2's fairness rule. Base confirmation policy on credible concentration and propagation. A one-miner network has no independent source of confirmations. |

The default demo uses 1 s spacing and a 20 s half-life. The saved global testnet uses 5 s and 20 s. Both differ from the published production candidate of 120 s and 48 hours. The private recommendation applies to a *new* chain. Changing $H$ on an existing chain needs coordinated consensus activation so historical targets still replay. [CLI defaults](../prototype/cmd/srn/main.go#L201) · Global testnet parameters (omitted from the public snapshot) · [Protocol parameter table](../spec/protocol-v0.1.md#L413)

## Defects, evidence and reproduction

| Gated check | Result on the reviewed code | Repair |
|---|---|---|
| Integer model against Go | **Passed**, 52 of 52 acceptance counts | Preserve the cross-language vectors. |
| Positive clock parameters | **Failed**. Configuration validation accepted zero and negative spacing and half-life. A zero half-life reaches a zero divisor in ASERT. A5 previously identified incomplete numeric validation. | Require positive spacing and half-life at configuration load and genesis creation. [Validation](../prototype/internal/chain/state.go#L50) · A5, L6 (omitted from the public snapshot) |
| CLI spacing and stability | **Failed**. Generating a new chain at 120 s spacing produced $H=20$ s, so $k=4.159$ and the local mean-wait derivative is $-3.159$. | Expose a half-life setting and choose a stable spacing-aware default. Preserve the existing 1 s demo profile. [Genesis constructor](../prototype/cmd/srn/main.go#L239) |
| Equal-work selection | **Failed**. The current full-node expression gives pairwise replacement at probability $1/2$, even after a third distinct tip. | Use the multiway rule above or narrow the protocol's fairness claim to the implemented two-tip case. [Fork choice](../prototype/internal/chain/chain.go#L280) |

Run the simulator at the repository root. It prints the fixed-seed data, Figure 1, the parameter table and the failed periodic prediction. Run Go from `prototype` with cached dependencies. All Go packages and tests compiled with the A8 gate disabled. The chain and cryptography test suites and module-wide `go vet` passed. The full integration suite includes TCP listeners and was outside the offline run. The A8 findings above used the production sources at `private revision`.

~~~sh
python3 -I sim/asert_a8.py
cd prototype
GOPROXY=off SRN_A8=1 go test -count=1 -run '^TestA8PoW$' -v ./internal/attacks
GOPROXY=off go test ./internal/chain ./internal/pqc
GOPROXY=off go vet ./...
~~~

**Source status, 6 December 2026.** Checked directly in the repository were the Go rules and defaults, the protocol and security claims, A2's derivations, A5's earlier review, and the local prior-art survey. A1 covers monetary rewards and A3 covers cryptographic primitives. The Astra directory contains no A4 report. The source links for Brassard et al., Zalka, Childs–Eisenberg, Gilani et al., Sattath and Eyal–Sirer are literature **previously checked by the project**, with locators in A2 and the survey. They were not re-fetched for A8. The general element-distinctness exponent is **recalled** from Ambainis and also identified in the survey's discussion of collision-based work. No current literature search or quantum hardware measurement was performed. A8's recovery and oscillation results are derivations and simulations, pending any independent review for promotion into the specification. [A2 literature register](A2-pow-consensus.md#L229) · [Survey, §5](../survey/prior-art.md#L1269) · [Ambainis](https://arxiv.org/abs/quant-ph/0311001) · [Security claims](../spec/security.md#L24)
