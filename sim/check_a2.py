#!/usr/bin/env python3
"""Independent recomputation of the numeric checks in astra/A2-pow-consensus.md."""
import math, itertools
from fractions import Fraction as Fr
from math import comb
bad = 0
def chk(name, got, want, tol=1e-6):
    global bad
    ok = abs(float(got) - float(want)) <= tol * max(1, abs(float(want)))
    bad += not ok
    print(f"{'OK ' if ok else 'MISMATCH'} {name}: got {float(got):.10g} want {float(want):.10g}")

def ff(z, k):
    r = 1
    for i in range(k): r *= (z - i)
    return r

def mu(n, M, L):  # Theorem 3: E[C] = (n)_l^2 (M)_L / (L n^{2L})
    l = L // 2
    return Fr(ff(n, l) ** 2 * ff(M, L), L * n ** (2 * L))

# 1. graph expectations
mu_lap = mu(2**16, 2**16, 12); mu_prod = mu(2**29, 2**29, 42)
chk("mu laptop", mu_lap, 0.0832113464164, 1e-10)
chk("mu production", mu_prod, 0.0238094669989, 1e-10)
for name, m, want in (("laptop", mu_lap, 192.782), ("production", mu_prod, 672.502)):
    a = 1/16
    chk(f"nonces/win {name} a=1/16 (Poisson)", 1/(1-math.exp(-a*float(m))), want, 1e-5)
for name, m, want in (("laptop", mu_lap, 12.525), ("production", mu_prod, 42.502)):
    chk(f"nonces/win {name} a=1", 1/(1-math.exp(-float(m))), want, 1e-4)
# finite bounds: a mu (1 - a B/2) <= p_g <= a mu
def Bterm(n, L):
    l = L // 2
    mu0 = Fr(ff(n, l) ** 2 * ff(n - L, L), L * n ** (2 * L))
    return mu0 + Fr(2, L) * sum(comb(L, 2 * s) * Fr(L, n) ** s for s in range(1, L // 2 + 1))
for name, n, L, lo, hi in (("laptop", 2**16, 12, 192.2814, 192.7939), ("production", 2**29, 42, 672.0016, 672.5021)):
    a = Fr(1, 16); m = mu(n, n, L); Bv = Bterm(n, L)
    up = a * m; low = a * m * (1 - a * Bv / 2)
    chk(f"{name} nonce mean lower bound 1/p_g_max", 1 / up, lo, 1e-6)
    chk(f"{name} nonce mean upper bound 1/p_g_min", 1 / low, hi, 1e-6)
# 2x2 graph enumeration: n=2, M=5, L=4 -> E[C] = 0.46875, Pr(C>0) = 0.234375 (240 of 1024)
pairs = [(u, v) for u in range(2) for v in range(2)]
tot_c = 0; winning = 0
for g in itertools.product(pairs, repeat=5):
    # labelled 4-cycles: choose edges e1..e4 distinct labels covering (0,0),(0,1),(1,1),(1,0) arrangement -> a 4-cycle uses all 4 pairs once
    c = 0
    for combo in itertools.combinations(range(5), 4):
        if sorted(g[i] for i in combo) == sorted(pairs): c += 1
    tot_c += c; winning += c > 0
chk("2x2 labelled squares total", tot_c, 480); chk("2x2 graphs with a square", winning, 240)
chk("2x2 E[C]", Fr(tot_c, 1024), 0.46875); chk("2x2 Pr(C>0)", Fr(winning, 1024), 0.234375)
chk("2x2 E[C] formula", mu(2, 5, 4), 0.46875)

# 3. quantum fixture: p = 2^-32, t0 = tG = 1 ms, tau = 1 s, j = 999
p = 2.0 ** -32; th = math.asin(math.sqrt(p)); j = 999
s = math.sin((2 * j + 1) * th) ** 2
chk("s_j", s, 0.000930103, 1e-5)
w = 1e-3 + j * 1e-3
H = s / (p * w)
chk("H_j trials/s", H, 3994762, 1e-5)
Rc = 1e8
chk("machines to match 20% of classical", math.ceil(0.2 * Rc / H), 6)
chk("machines to hold 20% of combined", math.ceil(0.2 * Rc / (0.8 * H)), 7)
lam = Rc * p
for m in range(1, 20):
    Sm = 1 - (1 - s) ** m
    PQ = Sm / (math.exp(lam * w) - 1 + Sm)
    if PQ >= 0.2: break
chk("synchronized race fleet", m, 7)
chk("one-machine race equivalent", Rc * s / (math.exp(lam * w) - 1), 3948437, 1e-5)

# 4. integer ASERT vectors
def F(f):
    return 65536 + ((195766423245049 * f + 971821376 * f * f + 5127 * f ** 3 + 2 ** 47) >> 48)
chk("F at half half-life", F(32768), 92674)
def asert(A1, delta, Hl):
    b = int(65536 * delta / Hl)  # trunc toward zero
    k = b // 65536; f = b - k * 65536
    num = A1 * F(f)
    val = (num << k) // 65536 if k >= 0 else num // (65536 << -k)
    return min(2 ** 256, max(1, val))
A1 = 2 ** 252; Hl = 172_800_000
chk("ASERT on schedule", asert(A1, 0, Hl), 2 ** 252)
chk("ASERT one half-life late", asert(A1, Hl, Hl), 2 ** 253)
chk("ASERT one half-life early", asert(A1, -Hl, Hl), 2 ** 251)

# 5. Rosenfeld P_k and minimal k at 1e-6
def P(k, q):
    q = Fr(q); h = 1 - q
    return 2 * sum(comb(2 * k - 1, jj) * q ** jj * h ** (2 * k - 1 - jj) for jj in range(k, 2 * k))
def P_alt(k, q):
    q = Fr(q); h = 1 - q
    return 1 - sum(comb(k + m - 1, m) * (h ** k * q ** m - q ** k * h ** m) for m in range(k))
for q, kwant, pprev, pk in ((Fr(1, 10), 12, 2.70613e-6, 9.35154e-7), (Fr(2, 10), 28, 1.02229e-6, 6.43202e-7), (Fr(3, 10), 69, 1.16977e-6, 9.75940e-7)):
    k = next(k for k in range(1, 200) if P(k, q) <= Fr(1, 10 ** 6))
    chk(f"min k q={float(q)}", k, kwant)
    chk(f"P_k-1 q={float(q)}", P(k - 1, q), pprev, 1e-5); chk(f"P_k q={float(q)}", P(k, q), pk, 1e-5)
    assert P(k, q) == P_alt(k, q), "two Rosenfeld forms disagree"
def nak(k, q):
    h = 1 - q; lam = k * q / h
    return 1 - sum(math.exp(-lam) * lam ** m / math.factorial(m) * (1 - (q / h) ** (k - m)) for m in range(k + 1))
for q, kw in ((0.1, 11), (0.2, 21), (0.3, 49)):
    chk(f"Nakamoto k q={q}", next(k for k in range(1, 200) if nak(k, q) <= 1e-6), kw)
# selfish mining thresholds
for g, want in ((0, 1 / 3), (0.5, 0.25), (1, 0)):
    chk(f"selfish threshold gamma={g}", (1 - g) / (3 - 2 * g), want)

# 6. wire capacity
chk("raw hybrid sig bytes", 3309 + 7856, 11165); chk("pair-encoded", 3309 + 7856 + 8, 11173)
chk("first-spend pub bytes", 1952 + 32 + 8, 1992)
chk("transfers/target block", (1048576 - 4096) // 11520, 90); chk("TPS target", 90 / 120, 0.75)
chk("transfers/cap block", (2097152 - 4096) // 11520, 181)
chk("first spends at cap", 2093056 // 13568, 154)
chk("channel payments/s at target", 0.75 * 1024 / 2, 384); chk("channel payments/s at cap", 181 / 120 * 1024 / 2, 772.2666667)
chk("JSON target", 1044480 // 15154, 68); chk("JSON cap", 2093056 // 15154, 138)

# 7. propagation
D = 2 * (8 * 2097152) / 20e6 + 0.70
chk("Delta", D, 2.37772); chk("competing discovery bound", 1 - math.exp(-D / 120), 0.0196193, 1e-5)
chk("Delta for 2%", -120 * math.log(0.98), 2.42432)
print("\nALL A2 CHECKS REPRODUCED" if bad == 0 else f"\n{bad} MISMATCHES"); raise SystemExit(bad)
