--------------------------- MODULE LaneSettlement ---------------------------
EXTENDS Naturals, Sequences

CONSTANTS Widths, Deposit, Unit, IssueBps, BurnBps
Lanes == 1..Len(Widths)
RECURSIVE Prefix(_, _)
Prefix(v, i) == IF i = 0 THEN 0 ELSE Prefix(v, i - 1) + v[i]
Total(v) == Prefix(v, Len(Widths))
Min(a, b) == IF a < b THEN a ELSE b
GlobalFace(k) == Min(Deposit, k * Unit)
Budget(i) == GlobalFace(Prefix(Widths, i)) - GlobalFace(Prefix(Widths, i - 1))
Gross(k) == [i \in Lanes |-> Min(Budget(i), k[i] * Unit)]
Issue(x) == (IssueBps * x) \div 10000
NetBurn(x) == ((BurnBps - IssueBps) * x + 9999) \div 10000
Burn(x) == Issue(x) + NetBurn(x)
Net(x) == x - NetBurn(x)
Shares(g) == [i \in Lanes |-> Net(Prefix(g, i)) - Net(Prefix(g, i - 1))]
ASSUME /\ Deposit > 0 /\ Unit \in 1..Deposit /\ Len(Widths) > 0
       /\ \A i \in Lanes : Widths[i] > 0
       /\ Total(Widths) = (Deposit - 1) \div Unit + 1
       /\ IssueBps \in 0..9999 /\ BurnBps \in (IssueBps + 1)..10000

\* Model instance for TLC. The last unit has a partial face.
ExampleWidths == <<2, 1, 2>>
Zero == [i \in Lanes |-> 0]
VARIABLES phase, expired, released, best, redeemed, escrow, payout, refund,
          burned, issued, closes
vars == <<phase, expired, released, best, redeemed, escrow, payout, refund,
          burned, issued, closes>>
Init == /\ phase = "serving" /\ expired = FALSE /\ escrow = Deposit
        /\ released = Zero /\ best = Zero /\ redeemed = Zero /\ payout = Zero
        /\ refund = 0 /\ burned = 0 /\ issued = 0 /\ closes = 0

\* A verified witness can authorize only its own released lane prefix.
Release(i, k) ==
    /\ phase = "serving" /\ ~expired /\ k > released[i]
    /\ released' = [released EXCEPT ![i] = k]
    /\ UNCHANGED <<phase, expired, best, redeemed, escrow, payout, refund, burned, issued, closes>>
Accept(i, k) ==
    /\ phase = "serving" /\ ~expired /\ best[i] < k /\ k <= released[i]
    /\ best' = [best EXCEPT ![i] = k]
    /\ UNCHANGED <<phase, expired, released, redeemed, escrow, payout, refund, burned, issued, closes>>
Freeze ==
    /\ phase = "serving" /\ phase' = "frozen"
    /\ UNCHANGED <<expired, released, best, redeemed, escrow, payout, refund, burned, issued, closes>>
Expire ==
    /\ phase \in {"serving", "frozen"} /\ ~expired /\ expired' = TRUE
    /\ UNCHANGED <<phase, released, best, redeemed, escrow, payout, refund, burned, issued, closes>>

\* The ledger may see an older valid prefix or an omitted lane (k[i] = 0).
\* An honest payee submits k = best after freezing. The accounting properties
\* must hold for every authenticated claim vector, independent of this choice.
Claim(k) ==
    LET g == Gross(k)
        x == Total(g)
        share == Shares(g)
    IN  /\ phase = "frozen" /\ ~expired
        /\ \A i \in Lanes : k[i] <= released[i]
        /\ phase' = "claimed" /\ escrow' = 0 /\ closes' = closes + 1
        /\ payout' = [i \in Lanes |-> payout[i] + share[i]]
        /\ redeemed' = [i \in Lanes |-> redeemed[i] + k[i]]
        /\ refund' = refund + (Deposit - x)
        /\ burned' = burned + Burn(x) /\ issued' = issued + Issue(x)
        /\ UNCHANGED <<expired, released, best>>
Refund ==
    /\ phase \in {"serving", "frozen"} /\ expired
    /\ phase' = "refunded" /\ escrow' = 0 /\ closes' = closes + 1
    /\ refund' = refund + Deposit
    /\ UNCHANGED <<expired, released, best, redeemed, payout, burned, issued>>

\* Enumerate each lane's possible witness depths directly.
RECURSIVE PrefixVectors(_)
PrefixVectors(i) == IF i = 0 THEN {<<>>}
                    ELSE {Append(p, k) : p \in PrefixVectors(i - 1), k \in 0..Widths[i]}
Next == \/ \E i \in Lanes : \E k \in 1..Widths[i] : Release(i, k) \/ Accept(i, k)
        \/ Freeze \/ Expire \/ Refund
        \/ \E k \in PrefixVectors(Len(Widths)) : Claim(k)
Spec == Init /\ [][Next]_vars

TypeOK == /\ phase \in {"serving", "frozen", "claimed", "refunded"} /\ expired \in BOOLEAN
          /\ \A i \in Lanes : /\ released[i] \in 0..Widths[i] /\ best[i] \in 0..released[i]
                               /\ redeemed[i] \in Nat /\ payout[i] \in Nat
          /\ escrow \in Nat /\ refund \in Nat /\ burned \in Nat /\ issued \in Nat /\ closes \in Nat
Conservation == escrow + Total(payout) + refund + burned = Deposit + issued
NoDoubleSpend == closes <= 1 /\ \A i \in Lanes : redeemed[i] <= released[i]
BestClaimEnabled == (phase = "frozen" /\ ~expired) => ENABLED Claim(best)
SettlementRule ==
    LET g == Gross(redeemed)
        x == Total(g)
    IN  /\ x <= Deposit /\ \A i \in Lanes : payout[i] <= g[i] /\ g[i] <= Budget(i)
        /\ (phase = "claimed" => (payout = Shares(g) /\ refund = Deposit - x
                                   /\ burned = Burn(x) /\ issued = Issue(x)))
        /\ (phase = "refunded" => (payout = Zero /\ refund = Deposit /\ burned = 0 /\ issued = 0))
        /\ (phase = "claimed" /\ redeemed = best => Total(payout) = Net(Total(Gross(best))))
=============================================================================
