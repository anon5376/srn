# A8 · Name rent, the supply floor and E2

**The 46-year figure reproduces.** At two turnovers per year, a million long names burning 1% of genesis supply each year exhaust the *assumed payment stream* in 46.209812 years. A funded SRN ledger cannot follow that stream to zero. Even scrapping name rent would leave high-use supply tending to zero in the divisible model. A guaranteed minimum share of genesis therefore requires a monetary rule that also covers ordinary fees and settlement burns.

**Recommendation.** Keep burning the full genesis-tier charge. At renewal, charge the larger of that tier and 1% of a binding, funded cash bid for the name. Set the miner's minimum per block to one genesis-sized floor reward. Enforce a post-block stock of at least 10% of genesis, with a recovery schedule for a fork that starts below it. These parameters are policy choices. Under the reference high-use workload, the nominal reward supports a 20% equilibrium before the 10% limit binds. At that limit, competing burns can delay a renewal or a channel claim. This is a research proposal. The Go consensus rules still implement v0.2.

## 1. What v0.2 actually charges

Let $S_0>0$ be genesis atoms, $S_h$ the parent stock including open channel deposits, and $N$ the configured number of monetary blocks per year. Put $\delta=b-\alpha=0.02$, with $b=0.03$, $\alpha=0.01$ and $\epsilon=0.02$. For a valid top-level label of length $L$, write $d_L=10^{\min(8,L+3)}$ and $F_0(L)=\lceil S_0/d_L\rceil$. Each successful reveal or renewal burns one fee. On a released name, a reveal adds $\lceil m F_0(L)(W-d)/W\rceil$ for $0\le d<W$, with age $d$ measured from the end of grace. The premium is zero from $W$ onward. Ordinary renewals pay no premium. The defaults at the council's block spacing are $m=100$ and $W=20{,}160$. [Price functions](../prototype/internal/chain/names_v2.go#L146) · [Payment and eligibility](../prototype/internal/chain/names_v2.go#L410) · [Protocol §5c.1](../spec/protocol-v0.1.md#L182)

**Theorem 1 — exact funded accounting.** Write $D_h$ for actual base fees plus $\sum_j\lceil\delta x_{hj}\rceil$ over settled claims of face $x_{hj}$. Write $R_h$ for the sum of that block's rent and premiums, counted once. For a positive parent, $f(s)=\max(1,\lfloor\epsilon s/N\rfloor)$. In representable arithmetic,

$$S_{h+1}=S_h+f(S_h)-D_h-R_h,\qquad 0\le D_h+R_h\le S_h.$$

**Proof.** Each claim's issued $\lfloor\alpha x\rfloor$ cancels the same part of its gross burn. Every other net destruction is a funded base fee or name charge. Transfers, tips and escrow movements conserve atoms. The miner's floor uses the saved parent and is credited after transactions. Thus $S_{h+1}\ge f(S_h)\ge1$. Name and premium counters are components of the total burn. Adding those counters to the total would double-count. The proof assumes valid parameters and checked or representable arithmetic. [Settlement, floor and block application](../prototype/internal/chain/state.go#L509) · [Name debit and counters](../prototype/internal/chain/names_v2.go#L540) · A7 S1–S4, including integer range limits (omitted from the public snapshot)

The integer rule also has a closed sum for a dated history. Set $e=\epsilon/N$, $X_h=\sum_j x_{hj}$, and let $A_h$ be actual base fees. The rounding correction is

$$u_h=f(S_h)-eS_h-\sum_j(\lceil\delta x_{hj}\rceil-\delta x_{hj}).$$

Then $S_n=(1+e)^n S_0+\sum_{h<n}(1+e)^{n-1-h}(u_h-\delta X_h-A_h-R_h)$. Substitution proves the identity by induction. The absolute parent-floor error is less than one atom. Each settlement ceiling adds less than one atom. Each tier ceiling raises its unrounded fee by less than one atom *per name*, and the premium uses that already-rounded fee. A four-block example with a release premium, separate settlement ceilings and an empty block closes at **99,999,850 atoms** both by direct integer updates and by the exact rational sum. Future transactions and rounding residues are inputs to the identity.

## 2. Fixed demand and the 46-year result

In the reference model, annual turnover is $v$, base fees consume $\phi=0.005$ of settled value, and a fixed portfolio pays $B$ atoms per year. Use $a=\epsilon-(\delta+\phi)v$. The familiar $B/S_0=0.01$ assumes one paid term per year, a million names with $L\ge5$, and a genesis divisible by $10^8$. For a genesis of 100,000,001 atoms, the same renewals cost 2,000,000 atoms, about 2% of genesis. The simulator's $N=525{,}600$ and the council's 120-second calendar with $N=262{,}800$ describe different clocks. Actual term length and monetary blocks per year are separate configuration fields. [Reference scenarios](../sim/econ.py#L20) · [Genesis parameters](../prototype/cmd/srn/main.go#L240) · [Term scaling](../prototype/internal/chain/names_v2.go#L97)

**Theorem 2 — collapse threshold.** Start at stock $s>0$. For $B>0$ the uniformly billed divisible model has $\dot S=aS-B$. Its solution is $S(t)=B/a+(s-B/a)e^{at}$ for $a\ne0$ and $S(t)=s-Bt$ for $a=0$. Multiplying by $e^{-at}$ and integrating gives these formulas.

| Condition | Result |
| --- | --- |
| $a<0$, or $a>0$ and $as<B$ | The first zero is $t_*=-\log(1-as/B)/a$. |
| $a=0$ | The first zero is $s/B$. |
| $a>0$ and $as=B$ | Stock stays at the unstable equilibrium $B/a$. |
| $a>0$ and $as>B$ | Stock grows and $B/S$ tends to zero. |
| $B=0$ | Stock is $s e^{at}$ and stays positive at every finite time. For $a<0$ it tends to zero. |

In every finite-crossing case $B/S(t)$ diverges as $t$ approaches $t_*$ from below. A fixed block grid has a last positive sample, and a funded atomic history has $S\ge1$. Neither exhibits a literal infinite ratio on that history. The instantaneous turnover threshold is $(\epsilon-B/S)/(\delta+\phi)$, which is 0.4/year at genesis in the example and 0.8/year without rent. [E5 and E6](../spec/economics.md#L42)

**Discrete version.** Let $q=1+a/N>0$. Uniform billing gives $S_n=q^n s-(B/N)(q^n-1)/(q-1)$, or $s-nB/N$ if $q=1$. For arbitrary dates and time-dependent turnover, set $Q_n=\prod_{h<n}q_h$ and $Q_0=1$. Dividing each recurrence by $Q_{h+1}$ and summing gives

$$S_n=Q_n\left(s-\sum_{h<n}R_h/Q_{h+1}\right).$$

The first nonpositive modeled stock is exactly the first crossing of $s$ by the discounted charges. For a repeated term of $T$ blocks, the term map is $S' = M S-C$, with $M=\prod_{j<T}q_j$ and $C=\sum_{j<T}R_j\prod_{j<k<T}q_k$. Iteration gives $M^n s-C(M^n-1)/(M-1)$, or $s-nC$ at $M=1$. This permits lumpy renewals and releases without smoothing their fees. Actual balances and block space can disqualify a payment earlier.

At $v=2$, $a=-0.03$ and $B=0.01S_0$, the continuous zero is $\log(4)/0.03$. The first nonpositive uniform block is **24,287,877**, at 46.209811644 years. The existing daily reporter returns **day 16,867**, or 46.210958904 years. Setting the modeled base-fee burn to zero while holding turnover and rent fixed moves the continuous crossing to **54.930614 years**. [Existing daily simulation](../sim/econ_names.py#L26)

Synchronized annual billing also fails around year 46. With the first charge at $t=0$, installment 47 at $t=46$ finds only 0.005828128 $S_0$. With the first charge at $t=1$, installment 46 at $t=46$ finds 0.008343914 $S_0$. Both owe 0.01 $S_0$. These instantaneous cohorts illustrate billing phase and previous prepayment. Actual block capacity would spread such a cohort over multiple blocks.

## 3. Which supply indexes preserve E2

**Theorem 3 — the one-atom test.** With common non-name burn, let the net name burn on a fixed collection of operations be $r(s)$ and the parent reward $m(s)$. The successor difference between adjacent parents is $1+\Delta m-\Delta r$, where $\Delta g=g(s+1)-g(s)$. Non-reversal requires $\Delta r\le1+\Delta m$. For an existing one-atom gap to persist strictly, the integer condition is $\Delta r\le\Delta m$. This follows by subtraction. Applying the inequality at successive integers covers larger gaps.

| Calendar | Parents in atoms | Parent rewards | Two long-name fees | Successors, smaller parent first |
| --- | --- | --- | --- | --- |
| Council, 262,800 blocks/year | 100,000,000 and 100,000,001 | 7 and 7 | 2 and 4 | **100,000,005 and 100,000,004** |
| Simulator, 525,600 blocks/year | same | 3 and 3 | 2 and 4 | **100,000,001 and 100,000,000** |

Common base fees subtract equally from both columns. Pricing the second renewal on the residual stock repairs weak ordering for base rent alone, since $s-\lceil s/d\rceil=\lfloor(1-1/d)s\rfloor$ is monotone. But even the first fee in this example maps both parents to 99,999,999 before the reward. A surviving gap needs the stricter condition. The council's disagreement about the release multiplier concerns price calibration. Its supply counterexample needs no premium. Council §1 and dissent (omitted from the public snapshot) · [A1 T3 and T7](A1-relay-economics.md#L31)

A modified current-supply index *can* preserve the strict result. For a supply-independent gross bill $G$, burn only $\min(G,\lfloor f(s)/2\rfloor)$ in aggregate and transfer the balance. Net issuance from the floor is then $\max(f(s)-G,\lceil f(s)/2\rceil)$, nondecreasing in $s$. The one-atom test holds even at the switch. This caps name destruction while leaving the no-name, high-turnover path free to shrink. Paying the transfer to the current miner also allows a self-mining holder to recover that portion. The recommendation below keeps the entire holding charge irrecoverable.

## 4. A rent that prices a funded offer and protects stock

Use the following three rules together.

1. **Charge for holding.** For a new label, charge its v0.2 tier $F_0$. For each renewal, use $P_i$, the largest atom-denominated purchase bid for that label still fully escrowed and binding at the term's quote height. With no eligible bid, $P_i=0$. Burn $G_i=\max(F_0(L_i),\lceil P_i/100\rceil)$. Retain the existing release premium calculated on $F_0$, and carry a released label's last assessed $G_i$ through its Dutch window. A holder who mines its own block pays the full charge.
2. **Minimum miner issuance.** Set $c=\max(1,\lceil\epsilon S_0/N\rceil)$ and $m(s)=\max(f(s),c)$. When stock falls, this keeps the miner's minimum fixed in atoms. It raises issuance relative to v0.2 and can dilute holders. It creates room for ordinary renewals without consuming the reserve in the reference workload.
3. **Minimum total stock.** Set $K=\lceil S_0/10\rceil$. Once active at $K$, admit a funded block only if $D_h+R_h\le S_h+m(S_h)-K$. Apply this check to all net burns after computing the full candidate, including on a block with no names. Reject a crossing atomically. Clipping the result to $K$ would silently forgive part of a burn and can erase an E2 gap.

**Theorem 4 — portfolio cost, reserve and strict E2.** Holding a portfolio for one additional paid term costs at least $\max(\sum_i F_0(L_i),\,0.01\sum_i P_i)$ atoms, before premiums and ordinary fees. Every accepted post-block stock after the reserve reaches target is at least $K$. On two jointly feasible histories with the same nominal ordinary flows, name operations, funded bids, release ages and fee path, additional wash burn cannot raise supply. A positive supply gap persists.

**Proof.** Each charged integer dominates both its tier and its bid fraction. Sum the inequalities. Destruction gives the holder no miner rebate. The block inequality gives $S_{h+1}\ge K$ by substitution. For E2 let $\ell=S_{\rm clean}-S_{\rm wash}\ge0$, and let $w\ge0$ be the additional net burn including incremental base fees. Subtracting the two admitted updates gives $\ell'=\ell+m(S_{\rm clean})-m(S_{\rm wash})+w\ge\ell+w$. Induction proves persistence. In divisible units an additional face $x$ at fixed fees reduces the successor by $\delta x$. In atoms a separate positive claim burns $\lceil\delta x\rceil$. Padding an existing claim can tie. For E3, $\sum_j\lceil\delta x_j\rceil\ge\lceil\delta\sum_jx_j\rceil$, so splitting cannot save settlement burn. A changed winner, a displaced transaction, a different bid, or a subsequent change in the fee path requires its own comparison. [Scope of the original coupling](A1-relay-economics.md#L109)

**What counts as value.** The owner can accept the quoted cash bid, and no bidder can back two outstanding offers with the same atoms. A high bid exposes its author to purchase at that price. The owner retains transfer authorization. If executable bids cover a fraction $\eta$ of a portfolio's independently estimated value, the charge covers at least $0.01\eta$ of that value. The coverage $\eta$ needs market evidence. A protocol cannot guarantee a positive fraction of an unobserved private or off-chain valuation. Two identical ledgers charge the same rent even if one owner privately values the name arbitrarily more. Without bids, the old length tiers remain the measurable deterrent. For $S_0=10^{12}$ atoms, two long names with bids of 3,000,000 and 200,000 atoms cost 30,000 and 10,000 per term. Their 40,000-atom bill exceeds 1% of the combined bids, 32,000 atoms.

**Why change the monetary rule.** On a no-name history at $v=2$, v0.2's divisible stock is $(1-0.03/N)^h S_0$, which eventually falls below every positive fraction of genesis. All rent-only mechanisms agree on that history if they change nothing when no name is paid. An issuance cap or a different rent recipient cannot prove a uniform macroeconomic floor. In the funded atomic ledger, the existing universal bound is the parent reward, which can be one atom. A post-block stock guarantee includes open escrows. It provides no lower bound on exchange price, freely spendable balances, or the number of names people keep.

**Reference workload.** With no bids above the tier and rent spread evenly, put $s=S/S_0$, $\beta=B/S_0$ and $k=(\delta+\phi)v$. Below genesis, using divisible units, $\dot s=\epsilon-\beta-ks$. If $k>0$ and $0<(\epsilon-\beta)/k\le1$, this branch has the attracting equilibrium $s_*=(\epsilon-\beta)/k$. Starting at one, $s(t)=s_*+(1-s_*)e^{-kt}$. The corresponding block path is $s_*+(1-s_*)(1-k/N)^h$ for $0<k/N<1$. At high use, $k=0.05$, $\beta=0.01$ and $s_*=0.20>K/S_0=0.10$ in the example. The atomic reward rounds up by less than one atom per block. The table uses the divisible block model in all three columns.

| Years | v0.2, no rent | v0.2, fixed rent | Proposed, same fixed rent |
| ---: | ---: | ---: | ---: |
| 1 | 0.970446 | 0.960594 | 0.960984 |
| 10 | 0.740818 | 0.654424 | 0.685225 |
| 50 | 0.223130 | unfundable | **0.265668** |

At the 20% equilibrium, annual floor issuance is 10% of the then-outstanding stock. It offsets settlement, fee and rent destruction. With the reserve active, this portfolio's annual fixed bill is at most 10% of outstanding stock. It can still be unaffordable to particular owners. If $\beta\ge\epsilon$ and $k>0$, the tail alone gives no positive steady stock on this branch. When the guard binds at $S=K$, all burn classes together have at most $m(K)$ atoms of capacity for that block. A miner can choose among competing transactions, and an existing channel can miss its settlement deadline. Empty blocks rebuild headroom. The floor theorem guarantees stock, with that explicit cost in transaction availability.

## 5. Fork and migration

- Set a new activation height after Names v0.2. Below it, replay the existing rules, encodings and roots. At activation keep owners, policy keys, epochs, pending actions, commitments, expiry, grace and prepaid time. Apply the v0.2 price to a still-valid pre-fork commit when revealed, subject to the post-block stock limit. Charge the first new bid-based rent only when the label has had a full notice window. Honor each paid term through its existing expiry. [Existing activation and term semantics](../spec/protocol-v0.1.md#L175)
- Fix each renewal quote at the parent of the first block in its renewal window. For a quote predating activation use $P_i=0$. Publish the cut-off in advance. A qualifying buyer commits cash and a verifiable receiving policy, and remains bound through grace or completion of a timely accepted transfer. Pay the seller and transfer the name atomically under the existing owner's authorization. Return the escrow on a losing or expired bid. Bind the quote to the label and paid expiry so transfer, recovery and key rotation cannot reset it. Keep the highest qualifying bid and its escrow provable from chain state. A subsequent holder inherits the term's quote.
- On activation set $K_0=\min(K,S_{H-1})$ and $u=\max(1,\lfloor c/2\rfloor)$. The $j$th active block, counting from one, enforces $K_j=\min(K,K_0+ju)$. An empty block can always meet the next monetary threshold since $m(s)\ge c\ge u$. Starting below target takes at most $\lceil(K-K_0)/u\rceil$ accepted blocks to reach it. At or above target the full bound applies immediately. The example genesis gives $c=38{,}052$, $u=19{,}026$ and $K=100{,}000{,}000{,}000$ atoms.
- Include bid escrow in the conservation audit and state root. Use checked wide intermediates and reject unrepresentable results before crediting or burning. Recompute the reserve and bid snapshot on reorg from the selected parent. Before adopting the fork, replay across activation, exercise a pre-fork commit and prepaid term, test transfer during a frozen quote, and check a reserve-bound renewal and channel claim. The A8 simulator checks monetary transitions. The bid book, migration and consensus code still require implementation and replay.

Run **python3 -B sim/econ_names_a8.py** from the repository root for all numerical examples, the integer schedule, both rounding counterexamples, and the reserve boundary assertions. The original daily simulator independently reproduces the legacy figures. [A8 simulation](../sim/econ_names_a8.py) · [Original simulation](../sim/econ_names.py)
