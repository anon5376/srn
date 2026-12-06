#!/usr/bin/env python3
"""Independent recomputation of every numeric check in astra/A1-relay-economics.md
("Independent checks for Opus"). Each line prints the A1 prediction, our value, and OK/MISMATCH."""
import math, itertools
from fractions import Fraction as Fr
bad = 0
def chk(name, got, want, tol=1e-6):
    global bad
    ok = abs(got - want) <= tol * max(1, abs(want))
    bad += not ok
    print(f"{'OK ' if ok else 'MISMATCH'} {name}: got {got!r} want {want!r}")

# T1-T2: lottery burn 1, win 2 w.p. 1/4 -> -0.5 ; g-d=2, n=100, P=2: net 2 - 50k, break-even k = 0.04
chk("lottery EV", Fr(1,4)*2 - 1, -0.5)
chk("break-even k", 2*2/100, 0.04)

# T3: X=100, b=.03, a=.01 -> burn 3, issue 1, payee 98; f=1, t=3 internal fee payer
b, a, X, f, t = 0.03, 0.01, 100, 1, 3
chk("burn", b*X, 3); chk("issue", a*X, 1); chk("payee gets", X*(1-b+a), 98)
def coalition(payer, payee, feepayer, miner, tip):
    return -payer*X + payee*X*(1-b+a) - feepayer*(f+tip) + miner*tip
chk("closed coalition, internal miner", coalition(1,1,1,1,t), -3)
chk("closed coalition, external miner", coalition(1,1,1,0,t), -6)
chk("zero tip, internal miner", coalition(1,1,1,1,0), -3)
chk("zero tip, external miner", coalition(1,1,1,0,0), -3)
# every role partition with payer, payee, fee payer internal loses: enumerate miner membership and tips
assert all(coalition(1,1,1,m,tt) < 0 for m in (0,1) for tt in (0,1,5,100))

# Capital cost: 100 coins half a year at r=.05 -> 100(e^{.025}-1)
chk("capital cost", 100*(math.exp(0.05*0.5)-1), 2.531512)
# threshold benefit 3 vs wash cost 2 -> +1 ; two-block variant lambda=2, beta=1, qm=1/2, w=100: gain = (-d + qm(lambda b - e d)) w = 1 - e
e = 0.02/525600
chk("threshold rule gain", 3 - 0.02*100, 1)
chk("two-block subsidy gain", (-0.02 + 0.5*(2*0.03 - e*0.02))*100, 1 - e, tol=1e-9)

# T4: Wc=4096, p=.01, D=200 -> unpaid face 40.96, net (1-b+a) = 40.1408
chk("window face", 4096*0.01, 40.96); chk("window net", 4096*0.01*0.98, 40.1408)

# T5/T7: S=100, F=0, payments 100 then 98 under delta=.02 -> 96.04 before floor
chk("recirculation", 100 - 0.02*100 - 0.02*98, 96.04)
# T7 parent vs post-burn floor at S = 1/e atoms
inv_e = 525600/0.02
chk("1/e atoms", inv_e, 26_280_000)
chk("parent floor", math.floor(inv_e * 0.02/525600 + 1e-12), 1)
chk("post-burn floor (F=1)", math.floor((inv_e-1)*0.02/525600), 0)
# separate-floor rounding: 100 one-atom settlements vs one 100-atom at b=.03,a=.01
sep = lambda x: math.floor(.03*x + 1e-12) - math.floor(.01*x + 1e-12)
chk("separate floors 100x1 atom", sum(sep(1) for _ in range(100)), 0)
chk("separate floors 1x100 atom", sep(100), 2)
pad = lambda x: math.floor(Fr(1,4)*x) - math.floor(Fr(1,5)*x)
chk("padding 4 (b=1/4,a=1/5)", pad(4), 1); chk("padding 5", pad(5), 0)
mono = lambda x, bb, aa: math.ceil((bb-aa)*x)
chk("monotone 4", mono(4, Fr(1,4), Fr(1,5)), 1); chk("monotone 5", mono(5, Fr(1,4), Fr(1,5)), 1)
# T7 aggregate: eS=10, X=100, F=1, t=3 -> receipts 111, net supply change +7; +100 wash -> -2 more; 100->1 displaced -> +1.98
chk("gross receipts", 10 + 3 + 98, 111)
chk("net supply change", 10 + 1 - 3 - 1, 7)
chk("wash effect", -0.02*100, -2)
chk("displacement", 0.02*(100-1), 1.98)

# T6 fixed-coin reserve: N*nu = 2, S0 = 2C, d = .025 per eligible coin (delta .02 + phi .005)... A1 uses annual form
# S* = d nu C/(d nu - e) ; with annual rates: d*Nnu = .05, eps = .02 -> S* = .05/(.05-.02) C = 5C/3
Sstar = 0.05/(0.05-0.02)
chk("S*/C", Sstar, 5/3)
# discrete: S_n = S* + (1 + e - d nu)^n (S0 - S*), n = 10N, per-block rate (eps - d N nu)/N = -0.03/N
chk("S_10N / C", Sstar + (1 - 0.03/525600)**(10*525600) * (2 - Sstar), 1.913606)

# T10: q=.3 -> q^11, q^12, n_eta at 1e-6 = 12; heights example T=100, d_f=k=6, G=2
chk("q^11", 0.3**11, 1.77147e-6); chk("q^12", 0.3**12, 5.31441e-7)
chk("n_eta", math.ceil(math.log(1e-6)/math.log(0.3)), 12)
opps = lambda H, T=100, d=6, G=2: max(0, T - d - 1 - H - G)
chk("opps at H=79", opps(79), 12); chk("opps at H=80", opps(80), 11); chk("opps at H=93, G=0", opps(93, G=0), 0)
print("\nALL A1 CHECKS REPRODUCED" if bad == 0 else f"\n{bad} MISMATCHES")
raise SystemExit(bad)
