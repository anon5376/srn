# SRN economics v0.1: issuance, burn, proof of relay

Status labels: **PROVED** (written proof checked by Opus, or mechanized), **TESTED** (code passes; says nothing beyond the tested cases), **ASSUMED** (stated assumption), **BROKEN** (concrete attack), **OPEN**.

Sources: Astra A1 (astra/A1-relay-economics.md, theorem numbers T1–T10), Opus checks (astra/CHECKS.md), simulation (sim/econ.py, sim/check_a1.py, sim/out/), prototype (prototype/internal/chain/state.go).

## 1. The crux and the answer

**Crux.** A node can manufacture traffic to itself, and the resulting transcript (receipts, signatures, payments, settlements) can be identical to genuine traffic.

**Impossibility (PROVED, A1 T1–T2, re-derived by Opus).** If keys are free and a coalition can simulate every role, then any reward rule that reads only the public transcript pays the self-dealer the same expected reward as a genuine relay. So a transcript-only rule is self-dealing-proof only if, on every closed cycle, newly issued coins g never exceed coins the cycle destroys at the coalition's expense d (g ≤ d). Bandwidth cost does not rescue it: co-located keys exchange "traffic" in memory at zero marginal cost (A1 T2, "k → 0").

So "reward only real traffic" is impossible as specified. SRN does the strongest achievable thing: it makes fake traffic strictly unprofitable regardless of identity, by tying every relay-linked issuance to a larger burn paid by the same flow.

## 2. Rules (consensus)

Let δ = b − α > 0. Per block h with parent supply S_h:

| flow | formula | who |
|---|---|---|
| settlement of a channel claim of gross value x | burn B(x) = ⌊αx⌋ + ⌈δx⌉, issue I(x) = ⌊αx⌋, payee gets x − B(x) + I(x), payer gets the rest of the deposit | payee (relay or service) |
| base fee | base_fee × tx bytes, burned; EIP-1559-style update toward a target block size | burned |
| tip | to the block's miner | miner |
| floor | E_floor = max(1 atom, ⌊ε·S_h/N⌋), minted on the **parent** supply | miner |
| name fee (Names v0.1, below `names_v2_height`) | a fixed `fee_per_term` by name length (default 100/100/20/5/1 coins for 1/2/3/4/≥5 characters) at registration (reveal) and every renewal | burned (100 %) |
| name rent (Names v0.2, from `names_v2_height`) | F(L) = ⌈S₀/10^min(8, L+3)⌉ atoms per name per term (S₀ = genesis supply), at registration and every renewal, plus a falling release premium ⌈100F·(R−d)/R⌉ on a re-registration d < R = 28 days after a name leaves grace | burned (100 %) |

Supply recurrence (exact, divisible coins): S_{h+1} = (1 + ε/N)·S_h − δ·X_h − F_h − R_h, with X_h the settled value, F_h the base fees (base_fee × tx bytes only) and R_h every name burn in block h: the v0.1 per-term name fees below `names_v2_height`, the v0.2 rent and release premiums from it (the block's increase of the state field `burned_names`; R_h = 0 in a block without a name registration or renewal). Name burns are counted in R_h, never in F_h.

Name rent is indexed to the genesis supply S₀, not to the current supply, on purpose (research/names-council.md §1): indexing to the parent supply made the per-name rounding non-monotone (two long-name renewals burn 4 atoms at a parent supply of 100,000,001 and 2 at 100,000,000, so the larger chain ends smaller), which would break the E2 coupling argument. With S₀ indexing two chains that differ only in current supply burn exactly the same rent (`TestNamesV2RentTableAndSupplyIndependence`). The price is drift: rent is fixed in coins, so it grows relative to supply when supply shrinks.

Reference parameters (A1 T8; adopted): ε = 2 %/yr, b = 3 %, α = 1 % (so δ = 2 %, payee keeps 98 %), N = 525,600 blocks/yr (60 s blocks), base-fee burn for the scenarios φ = 0.5 % of settled value. The prototype genesis uses exactly these (prototype/cmd/srn/main.go).

## 3. Results

| # | Claim | Status | Evidence |
|---|---|---|---|
| E1 | A closed wash cycle of volume X costs the coalition δX plus every base fee and outside tip, for every split of payer/relay/receiver/miner roles; mining with the wash is dominated by mining without it. | PROVED (A1 T3, Opus re-derivation); TESTED | `TestSelfDealingLoses`, `TestAttackSockPuppetRelayFarm` (owner as payer, relay, receiver and miner; 1.21 M units of fake volume → net −522,744 units) |
| E2 | Fake volume can never raise supply: ∂S_{h+1}/∂w = −δ, and the gap persists in later blocks. | PROVED (A1 T3 coupling, T7) ; TESTED | sim/econ.py fake-traffic run: 10 y of self-settled 0.1·S0/yr lowers S_10 from 1.000000 to 0.980000 S0 |
| E3 | Rounding cannot be gamed: with monotone rounding every positive claim destroys ≥ δx, and neither splitting nor padding lowers the net burn. | PROVED (A1 T7); TESTED | `TestMonotoneRounding`. The first prototype rounded burn and issuance separately; 100 one-atom claims burned 0 (BROKEN, repaired) |
| E4 | Supply stays positive and the per-block miner reward is ≥ 1 atom at every height with S > 0: the system never runs out of rewards for block producers. | PROVED (A1 T7 with the parent-supply floor); TESTED (`FloorReward`) | The first prototype computed the floor on post-burn supply, which can round to 0 (BROKEN, repaired) |
| E5 | Supply growth rate a = ε − (δ + φ)·v_y, where v_y is annual settled turnover; supply shrinks iff v_y > ε/(δ + φ) = 0.8 / yr. **With Names v0.2** the rent adds a burn B fixed in coins (S₀-indexed): dS/dt = a₀·S − B with a₀ = ε − (δ + φ)·v_y, so the growth rate is a = a₀ − β(S) with β = B/S, no longer a constant; S(t) = B/a₀ + (S₀ − B/a₀)·e^{a₀t}. Supply then shrinks iff v_y > (ε − β)/(δ + φ), a lower turnover than 0.8/yr. Example (council): 10⁶ names of length ≥ 5 give B = 10⁶·10⁻⁸·S₀ = 0.01·S₀ per year, β = 1 %/yr at S = S₀. | β = 0: PROVED (A1 T5–T6). With rent: the closed form is the textbook solution of the linear ODE and matches the block-level simulation to 6 decimals (TESTED, `sim/econ_names.py`); **OPEN for the math agent**: a written proof of the discrete version (per-name ⌈·⌉ rounding, renewals at term boundaries rather than spread per block) and of E2/E3 with rent and premium in the recurrence | |
| E6 | The nine low/medium/high × 1/10/50-year supply ratios. | TESTED: independent block-level simulation reproduces all nine A1 predictions to 6 decimals. With name rent: TESTED by `sim/econ_names.py` (block-level, constant name count); table below. **Needs the math agent**: a name-demand model (E7), since a constant count of names is not a realistic closure when supply falls | tables below |
| E7 | Under a pure quantity-theory closure, real usage does not move the growth rate at all; a usage threshold needs real reserve demand L (P·S = L + K·U). | PROVED (A1 T6, re-derived) | The scenarios use the reserve closure; this is an ASSUMED money-demand model |
| E8 | Honest behaviour is always a best response. | FALSE (A1 T9): the payer withholds the last voucher (relay loses ≤ p·W_c); a payer who mines the last eligible block can censor a claim; a receiver gains nothing from signing receipts | Bounded, not eliminated; see security.md |
| E9 | Volume-based reputation is safe. | FALSE in general (A1 T3): wash costs δ per coin, so any selection benefit worth more than δ per coin of volume is farmable. SRN relay selection must not use self-reported or settled volume. | design rule |
| E10 | The floor and tips fund enough honest hash power. | ASSUMED/OPEN: needs real price, cost and attack-budget data (A1 T8 budget inequality a_m·P·(eS + t) ≥ c_H·H·τ) | |

### Supply simulation (sim/out/table.md)

Annual turnover v_y = z/(1 + z/4) with K = N/4 (reserve closure). Adoption: z rises logistically from 0.05 to 8 (midpoint year 15).

| scenario | v_y | 1 y | 10 y | 50 y |
|---|---|---|---|---|
| low | 0.2 | 1.015113 | 1.161834 | 2.117000 |
| medium | 0.8 | 1.000000 | 1.000000 | 1.000000 |
| high | 2.0 | 0.970446 | 0.740818 | 0.223130 |
| adoption | 0.07 → 2.67 | 1.018346 | 1.143073 | 0.216916 |

![supply](../sim/out/supply.svg)

Reading: issuance never stops (the floor is a constant fraction of supply); with low use supply grows ~1.5 %/yr; at v_y = 0.8 it is flat; with high use it shrinks ~3 %/yr. Over 50 years of high use, supply falls to 22 % of its start and stays positive (geometric decay, never zero in finite time). Real miner income per block is ε·L(1 + z/4)/N under this closure: it rises with usage even while coin supply falls.

### Supply with the Names v0.2 rent burn (sim/out/names-table.md)

Same rules and scenarios, plus a yearly name burn B = β₀·S₀ held constant in coins (`python3 sim/econ_names.py`; β₀ = 0 reproduces the table above exactly):

| scenario | β₀ | 1 y | 10 y | 50 y |
|---|---|---|---|---|
| low | 0.1 % | 1.014106 | 1.151045 | 2.042533 |
| medium | 0.1 % | 0.999000 | 0.990000 | 0.950000 |
| high | 0.1 % | 0.969460 | 0.732179 | 0.197234 |
| adoption | 0.1 % | 1.017337 | 1.132515 | 0.196667 |
| low | 1 % | 1.005038 | 1.053945 | 1.372333 |
| medium | 1 % | 0.990000 | 0.900000 | 0.500000 |
| high | 1 % | 0.960594 | 0.654424 | 0 at 46.2 y |
| adoption | 1 % | 1.008255 | 1.037498 | 0.014421 |

Reading: a burn fixed in coins is not a fraction of supply, so it does not decay with it. At β₀ = 1 % (10⁶ long names) and high use, holding the name count constant would burn the whole supply in 46 years; that cannot happen (rent is paid voluntarily from balances, so E4 holds), which means name demand must fall first, or names must become very expensive relative to supply. The council's "rent relative to supply grows 4.5× over 50 years of heavy use" ignored rent's own burn; with it, the growth is unbounded in the shrinking scenarios. This is the S₀-drift cost the council accepted, now quantified; a demand model (E7) is needed before any claim about real name prices.

## 4. Proof of relay, precisely

What a relay can prove, and what it cannot (A1 T4, survey §4):
- A relay holds hash-chain tokens released by the payer. A token for k units is a preimage only the payer could release (TESTED: forged and wrong-position preimages rejected; PROVED in the ROM by A3).
- The payer releases tokens only against B-signed delivery receipts for upstream bytes it actually sent, and for downstream bytes it actually received up to a per-response budget. Against an honest B the payer pays nothing for undelivered bytes (PROVED A1 T4). Against colluding R+B the payer can be charged for bytes it sent that were never delivered, at most p·s_A ≤ deposit (A1 T4 counterexample; residual, bounded).
- The relay's exposure to a payer who stops paying is at most p·W_c (PROVED A1 T4; TESTED `TestAttackPayerWithholdsRelayPayment`: the relay forwarded exactly 8,192 unpaid bytes with W_c = 8 KiB, then aborted).
- Receipts do not prove a physical route, independent demand, or usefulness (A1 T4). Nothing can, given transcript indistinguishability (§1).

So "proof of relay" in SRN is a payment-for-delivery protocol plus a burn bound; issuance never depends on a claim of real demand.

### Why prior systems did or did not stop self-dealing

Summarised from survey/prior-art.md §4 (primary sources) and A1 P1–P5 (independent derivation); both agree.

| system | what earns | self-dealing |
|---|---|---|
| Nym | stake + performance measured by network monitors | own customer packets do not change rewards (rewards don't read them); the risk moves to monitor bias and stake |
| Orchid | payer-funded probabilistic tickets | self-payment nets zero before fees; no fresh coins to farm |
| Helium (pre-2020) | data rewards from a fixed pool split by volume | farmed: one hotspot turned $145 of its own traffic into ~$21,000 (survey); fixed by paying 1:1 with burned Data Credits (HIP-10) |
| Theta | platform-funded edge rewards with a partial burn | a self-funded pool loses its burn; a share of an outside pool is not bounded by the burn |
| Filecoin | storage proofs (PoRep/PoSt) | proofs price real capacity, not independent demand; committed capacity with no customer is allowed by design |
| Pocket (PIP-41) | burns each app payment, mints back 97.5 % | the same burn-bounded idea as SRN (survey) — SRN's novelty is the proof and the payment-for-delivery layer, not the rule |

## 5. Open economic problems
1. Security budget adequacy in real terms (E10). Needs market data that does not exist for a new coin.
2. Fee-market behaviour with ~11 KB hybrid-signed transactions (A2 analyses capacity).
3. The money-demand closure (E7) is a modelling assumption; the shrink threshold depends on it.
4. Names v0.2 rent (E5/E6 above): no price oracle, so rent is set in coins, not in real value; long words can still be warehoused by wealthy buyers, and the release premium (100F) has no market evidence behind it (council §1, weakest setting). Needs the math agent: the discrete E5 with rent, and a name-demand model.
