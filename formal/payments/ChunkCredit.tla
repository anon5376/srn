---------------------------- MODULE ChunkCredit -----------------------------
EXTENDS Naturals
CONSTANTS Streams, Deposit, Unit, QuoteCap, Window, PeerWindow
Chats == 1..Streams
Min(a, b) == IF a < b THEN a ELSE b
MaxUnits == (Deposit - 1) \div Unit + 1
Face(v) == Min(Deposit, v * Unit)
RECURSIVE SumTo(_, _)
SumTo(f, i) == IF i = 0 THEN 0 ELSE SumTo(f, i - 1) + f[i]
Sum(f) == SumTo(f, Streams)
Risk(q, a) == [i \in Chats |-> IF q[i] > a[i] THEN q[i] - a[i] ELSE 0]
ASSUME /\ Streams > 0 /\ Unit \in 1..Deposit /\ QuoteCap \in Nat
       /\ Window \in Nat /\ PeerWindow \in Nat

\* Durable state. owed is the charge at the highest committed quote prefix.
\* Nondeterministic monotone advances also include ceiling jumps and flat fees.
VARIABLES best, allocated, owed, stopped
vars == <<best, allocated, owed, stopped>>
Zero == [i \in Chats |-> 0]
Init == /\ best = 0 /\ allocated = Zero /\ owed = Zero /\ stopped = {}

Accept(v) == /\ v > best /\ best' = v
             /\ UNCHANGED <<allocated, owed, stopped>>
Allocate(i, x) ==
    /\ x <= Face(best) - Sum(allocated)
    /\ allocated' = [allocated EXCEPT ![i] = @ + x]
    /\ UNCHANGED <<best, owed, stopped>>
Reserve(i, q) ==
    LET next == [owed EXCEPT ![i] = q]
        risk == Risk(next, allocated)
    IN  /\ i \notin stopped /\ q > owed[i]
        /\ risk[i] <= Window /\ Sum(risk) <= PeerWindow
        /\ owed' = next /\ UNCHANGED <<best, allocated, stopped>>
Cancel(i) == /\ i \notin stopped /\ stopped' = stopped \cup {i}
             /\ UNCHANGED <<best, allocated, owed>>
Next == \/ \E v \in 1..MaxUnits : Accept(v)
        \/ \E i \in Chats : Cancel(i)
                \/ (\E x \in 1..Deposit : Allocate(i, x))
                \/ (\E q \in 1..QuoteCap : Reserve(i, q))
Spec == Init /\ [][Next]_vars

TypeOK == /\ best \in 0..MaxUnits /\ allocated \in [Chats -> 0..Deposit]
          /\ owed \in [Chats -> 0..QuoteCap] /\ stopped \subseteq Chats
DistinctPaidValue == Sum(allocated) <= Face(best)
Windows == LET risk == Risk(owed, allocated) IN
           /\ \A i \in Chats : risk[i] <= Window
           /\ Sum(risk) <= PeerWindow /\ Sum(owed) <= Face(best) + PeerWindow

\* An arithmetic check on the literal quote rule, independent of Reserve.
\* Even granting each stream an entire window, does one shared voucher fund
\* every vector that the streams' individual checks would authorize?
LiteralQuoteImplication ==
    \A q \in [Chats -> 0..QuoteCap] :
        (\A i \in Chats : q[i] <= Face(best) + Window)
          => Sum(q) <= Face(best) + Streams * Window
=============================================================================
