------------------------------ MODULE Channel ------------------------------
(* SRN hash-chain payment channel under reorgs and censorship (spec §7).
   One payer P, one payee Q, one channel. The payer is adversarial: it may
   double-spend the funding balance, refund, and (as a miner coalition) censor
   up to M consecutive blocks and reorganise up to R times, each reorg replacing
   at most Dr blocks with Dr+1 attacker blocks. The payee is honest and follows
   a policy: accept tokens only once the open is Conf blocks deep, and broadcast
   its claim no later than height PolicyDeadline.
   Consensus rules modelled exactly as in prototype/internal/chain/state.go:
     open   valid iff height + DeltaSafe + 1 < T (expiry far enough ahead)
     claim  valid iff channel open & not closed & height + DeltaSafe < T & sender = payee
     refund valid iff channel open & not closed & height >= T
     open/spend each need the full balance B0 (they conflict).            *)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS T, DeltaSafe, M, R, Dr, Conf, PolicyDeadline, MaxUnits, MaxH

B0 == MaxUnits                     \* payer balance = deposit
Txs == {"open", "spend", "refund"} \cup {"claim"}

VARIABLES chain,     \* sequence of blocks; a block is a set of tx names
          tokens,    \* units the payee has accepted (cumulative hash-chain token)
          claimU,    \* units in the payee's broadcast claim (0 = not broadcast)
          bcast,     \* set of broadcast txs (payer's, payee's)
          censor,    \* consecutive blocks that excluded a valid pending claim
          reorgs

vars == <<chain, tokens, claimU, bcast, censor, reorgs>>

H == Len(chain)

(* Fold the chain into a ledger state; ok=FALSE if some tx is invalid where it sits. *)
Step(st, blk, h) ==
  LET o == "open" \in blk /\ ~st.opened /\ ~st.spent /\ h + DeltaSafe + 1 < T
      s == "spend" \in blk /\ ~st.opened /\ ~st.spent
      cl == "claim" \in blk /\ st.opened /\ ~st.closed /\ h + DeltaSafe < T
      rf == "refund" \in blk /\ st.opened /\ ~st.closed /\ h >= T /\ ~cl
      valid == /\ ("open" \in blk => o) /\ ("spend" \in blk => s) /\ ~(o /\ s)
               /\ ("claim" \in blk => cl) /\ ("refund" \in blk => rf)
  IN [ok |-> st.ok /\ valid,
      opened |-> st.opened \/ o, openH |-> IF o THEN h ELSE st.openH,
      spent |-> st.spent \/ s,
      closed |-> st.closed \/ cl \/ rf,
      paidQ |-> IF cl THEN claimU ELSE st.paidQ,
      refunded |-> IF rf THEN B0 ELSE IF cl THEN B0 - claimU ELSE st.refunded,
      claimed |-> st.claimed \/ cl, refundOnly |-> st.refundOnly \/ rf]

Init0 == [ok |-> TRUE, opened |-> FALSE, openH |-> 0, spent |-> FALSE, closed |-> FALSE,
          paidQ |-> 0, refunded |-> 0, claimed |-> FALSE, refundOnly |-> FALSE]

FoldSeq(c) == LET F[i \in 0..Len(c)] == IF i = 0 THEN Init0 ELSE Step(F[i-1], c[i], i) IN F[Len(c)]

L == FoldSeq(chain)
InChain(tx) == \E i \in 1..H : tx \in chain[i]
Pending == {tx \in bcast : ~InChain(tx)}
ValidAppend(c, blk) == FoldSeq(Append(c, blk)).ok
ClaimPendingValid == "claim" \in Pending /\ ValidAppend(chain, {"claim"})

Init == /\ chain = << >> /\ tokens = 0 /\ claimU = 0 /\ bcast = {"open"}
        /\ censor = 0 /\ reorgs = 0

(* payer pays one more unit; the payee accepts only on a Conf-deep open *)
Pay == /\ L.opened /\ H - L.openH + 1 >= Conf /\ tokens < MaxUnits /\ claimU = 0
       /\ H < PolicyDeadline   \* payee refuses tokens it could not safely claim
       /\ tokens' = tokens + 1 /\ UNCHANGED <<chain, claimU, bcast, censor, reorgs>>

PayeeClaim == /\ tokens > 0 /\ claimU = 0
              /\ claimU' = tokens /\ bcast' = bcast \cup {"claim"}
              /\ UNCHANGED <<chain, tokens, censor, reorgs>>

PayerTx == \E tx \in {"spend", "refund"} : tx \notin bcast /\ bcast' = bcast \cup {tx}
              /\ UNCHANGED <<chain, tokens, claimU, censor, reorgs>>

(* An honest payee never lets the chain pass its policy deadline unclaimed. *)
PolicyOK == (tokens > 0 /\ H >= PolicyDeadline) => claimU > 0

Mine == /\ H < MaxH /\ PolicyOK
        /\ \E blk \in SUBSET Pending :
             /\ ValidAppend(chain, blk)
             /\ (ClaimPendingValid /\ censor >= M) => "claim" \in blk  \* honest miners include it
             /\ chain' = Append(chain, blk)
             /\ censor' = IF ClaimPendingValid /\ "claim" \notin blk THEN censor + 1 ELSE 0
        /\ UNCHANGED <<tokens, claimU, bcast, reorgs>>

(* Attacker reorg: drop the last j <= Dr blocks, append j+1 attacker blocks with any
   valid payer txs (spend/refund) but never the payee's claim. *)
Reorg == /\ reorgs < R /\ H >= 1 /\ PolicyOK
         /\ \E j \in 1..Dr :
              /\ j <= H /\ H + 1 <= MaxH
              /\ LET base == SubSeq(chain, 1, H - j) IN
                 \E b1, b2, b3 \in SUBSET ({"spend", "refund"} \cap bcast) :
                   LET blocks == <<b1, b2, b3>>
                       newc == base \o SubSeq(blocks, 1, j + 1) IN
                   /\ j + 1 <= 3
                   /\ FoldSeq(newc).ok
                   /\ chain' = newc
         /\ reorgs' = reorgs + 1 /\ censor' = 0
         /\ UNCHANGED <<tokens, claimU, bcast>>

Next == Pay \/ PayeeClaim \/ PayerTx \/ Mine \/ Reorg
Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------
(* Invariants *)
TypeOK == L.ok
NoDoublePayout == ~(L.claimed /\ L.refundOnly)
Conservation == L.closed => L.paidQ + L.refunded = B0
NoOverClaim == L.paidQ <= tokens
(* Payee safety: once the chain is past T + Dr no reorg can touch heights < T,
   and the payee must have been paid everything it accepted. *)
PayeeSafe == (H >= T + Dr /\ tokens > 0) => (L.claimed /\ L.paidQ = tokens)
=============================================================================
