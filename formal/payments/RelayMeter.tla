----------------------------- MODULE RelayMeter -----------------------------
EXTENDS Naturals

CONSTANTS Openings, Deposit, Unit, Price, Window, Ahead, Cell, WordMax,
          KeepEveryOpening
Terms == 1..Openings
Min(a, b) == IF a < b THEN a ELSE b
MaxUnits == (Deposit - 1) \div Unit + 1
Face(v) == Min(Deposit, v * Unit)
Capacity(x) == Min(WordMax, (1024 * x) \div Price)
Limit(v) == Min(Capacity(Deposit), Capacity(Face(v)) + Window)
ASSUME /\ Openings > 0 /\ Deposit > 0 /\ Unit \in 1..Deposit /\ Price > 0
       /\ Window \in Nat /\ Ahead \in Nat /\ Cell \in 1..WordMax
       /\ KeepEveryOpening \in BOOLEAN

\* disk maps an absent record to zero. With one CID slot a replacement
\* clears every other term's entry. best abstracts a surviving verified token.
\* charged counts admissions in both directions, including recovery padding.
\* flight counts admissions that have yet to reach the peer or be discarded.
VARIABLES term, best, disk, credited, charged, flight, delivered
vars == <<term, best, disk, credited, charged, flight, delivered>>
Zero == [o \in Terms |-> 0]
Init == /\ term = 0 /\ best = Zero /\ disk = Zero /\ delivered = Zero
        /\ credited = 0 /\ charged = 0 /\ flight = 0

Start(o) ==
    /\ term = 0 /\ term' = o
    /\ credited' = best[o] /\ charged' = disk[o]
    /\ UNCHANGED <<best, disk, flight, delivered>>

Crash ==
    /\ term # 0 /\ term' = 0 /\ credited' = 0 /\ charged' = 0 /\ flight' = 0
    /\ UNCHANGED <<best, disk, delivered>>

SaveToken(v) ==
    /\ term # 0 /\ v > best[term]
    /\ best' = [best EXCEPT ![term] = v]
    /\ UNCHANGED <<term, disk, credited, charged, flight, delivered>>

Credit ==
    /\ term # 0 /\ credited < best[term] /\ credited' = best[term]
    /\ UNCHANGED <<term, best, disk, charged, flight, delivered>>

\* Corresponds to checked addition before comparison with the word-sized limit.
Fits(n) == charged + n <= Limit(credited)
Record(o, r) ==
    IF KeepEveryOpening THEN [disk EXCEPT ![o] = r]
    ELSE [j \in Terms |-> IF j = o THEN r ELSE 0]

Reserve(n) ==
    /\ term # 0 /\ Fits(n) /\ charged + n > disk[term]
    /\ disk' = Record(term, Min(Limit(credited), charged + n + Ahead))
    /\ UNCHANGED <<term, best, credited, charged, flight, delivered>>

Admit(n) ==
    /\ term # 0 /\ Fits(n) /\ charged + n <= disk[term]
    /\ charged' = charged + n /\ flight' = flight + n
    /\ UNCHANGED <<term, best, disk, credited, delivered>>

Finish(n, received) ==
    /\ term # 0 /\ n <= flight /\ flight' = flight - n
    /\ delivered' = IF received THEN [delivered EXCEPT ![term] = @ + n]
                                ELSE delivered
    /\ UNCHANGED <<term, best, disk, credited, charged>>

Next == \/ \E o \in Terms : Start(o)
        \/ Crash \/ Credit \/ \E v \in 1..MaxUnits : SaveToken(v)
        \/ \E n \in 1..Cell : Reserve(n) \/ Admit(n) \/ Finish(n, TRUE) \/ Finish(n, FALSE)
Spec == Init /\ [][Next]_vars

TypeOK == /\ term \in 0..Openings /\ best \in [Terms -> 0..MaxUnits]
          /\ disk \in [Terms -> 0..WordMax] /\ delivered \in [Terms -> Nat]
          /\ credited \in 0..MaxUnits /\ charged \in 0..WordMax
          /\ flight \in 0..charged
OneWindow == \A o \in Terms : delivered[o] <= Limit(best[o])
\* Every behavior in this module can precede on-chain settlement. In that
\* prefix the final cash paid is zero. This deliberately stronger test fails.
FinalCashWindow == \A o \in Terms : delivered[o] <= Limit(0)
ReservationCovers == \A o \in Terms :
    delivered[o] <= disk[o] /\ disk[o] <= Limit(best[o])
OtherReceiptsRetained == \A o, j \in Terms : \A r \in 1..Capacity(Deposit) :
    (o # j) => Record(o, r)[j] >= disk[j]
LiveCustody == term = 0 \/ (credited <= best[term] /\ charged <= disk[term]
                             /\ delivered[term] + flight <= charged)
=============================================================================
