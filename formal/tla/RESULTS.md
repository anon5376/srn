# TLA+ results: hash-chain channel under reorgs and censorship

Model: `Channel.tla` (consensus rules as in `prototype/internal/chain/state.go`), checked with TLC 2.x (tla2tools.jar, `run.sh`), exhaustive within the stated constants. Invariants: TypeOK, NoDoublePayout, Conservation, NoOverClaim, PayeeSafe.

Adversary: payer double-spends the funding balance, refunds, censors up to M consecutive blocks, and performs up to R reorgs, each replacing at most Dr blocks by Dr+1 attacker blocks. Honest payee: accepts tokens only when the open is Conf deep and the chain is below its policy deadline P; broadcasts its claim by height P.

Prediction written before running (LOG.md 2026-12-06): P_max = T − 2 − DeltaSafe − M − R·(Dr + 1 + M).

| run | T | DeltaSafe | M | R | Dr | Conf | P | predicted | TLC result | distinct states |
|---|---|---|---|---|---|---|---|---|---|---|
| base_dl7 | 14 | 0 | 1 | 1 | 2 | 3 | 7 | safe | no error | 6,312 |
| base_dl8 | 14 | 0 | 1 | 1 | 2 | 3 | 8 | PayeeSafe violated | PayeeSafe violated | 6,417 |
| conf2_neg | 14 | 0 | 1 | 1 | 2 | 2 | 7 | violated (Conf ≤ Dr: funding double-spend) | PayeeSafe violated | 8,169 |
| ds2_p5 | 14 | 2 | 1 | 1 | 2 | 3 | 5 | safe | no error | 3,911 |
| ds2_p6 | 14 | 2 | 1 | 1 | 2 | 3 | 6 | violated | PayeeSafe violated | 4,485 |
| r2_p9 | 20 | 0 | 1 | 2 | 2 | 3 | 9 | safe | no error | 22,151 |
| r2_p10 | 20 | 0 | 1 | 2 | 2 | 3 | 10 | violated | PayeeSafe violated | 21,967 |

Findings
1. NoDoublePayout, Conservation and NoOverClaim hold in every run (the claim window `h + DeltaSafe < T` and refund window `h ≥ T` are disjoint, and a channel closes on first settlement). PROVED for the model within these bounds (exhaustive).
2. Payee safety holds iff the payee claims by P_max = T − 2 − DeltaSafe − M − R(Dr + 1 + M) and accepts payment only once the open is Conf > Dr deep. Matches the prediction at all five boundary points. PROVED within bounds; the general formula is a conjecture supported by these points (Astra A3 asked to prove it).
3. A consensus-level DeltaSafe only shifts the payee's deadline down one-for-one (ds2 vs base). It adds no safety. Decision: DeltaSafe = 0 in the spec; safety lives in the payee policy (claim deadline, Conf > Dr).
4. First run found a modelling gap (open allowed at the expiry height; payee accepted tokens it could not claim). Fixed in the model by the open-expiry rule the prototype already enforces, plus the payee rule "no new tokens after P".
