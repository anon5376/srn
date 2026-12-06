#!/usr/bin/env python3
"""SRN monetary simulation (spec/economics.md). Standard library only.

Rules simulated block by block (exact integer-free recurrence, divisible coins):
    S_{h+1} = S_h + e*S_h + alpha*X_h - b*X_h - F_h,   e = eps/N
i.e. floor issuance on the parent supply, settlement issuance alpha*X, settlement
burn b*X, base-fee burn F = phi*X.

Usage closure (Astra A1 T6 "usage-sensitive closure", independently re-derived in
spec/economics.md): real reserves L plus working balances K*U, P*S = L + K*U, so the
coin value settled per block is X = v(U)*S with v(U) = U/(L+K*U). With K = N/4 and
z = N*U/L the annual turnover is v_y = z/(1+z/4).

Scenarios: low z=4/19 (v_y=0.2), medium z=1 (v_y=0.8), high z=4 (v_y=2),
adoption: z(t) logistic from 0.05 to 8 with midpoint 15 y.
Simulated for 1, 10, 50 years with N = 525,600 blocks/yr (60 s blocks).
"""
import json, math, os, sys

EPS, B, ALPHA, PHI = 0.02, 0.03, 0.01, 0.005
N = 525_600
DELTA = B - ALPHA

def vy(z):  # annual turnover for real usage z (K = N/4)
    return z / (1 + z / 4)

SCEN = {
    "low": lambda t: 4 / 19,
    "medium": lambda t: 1.0,
    "high": lambda t: 4.0,
    "adoption": lambda t: 0.05 + (8 - 0.05) / (1 + math.exp(-0.4 * (t - 15))),
}

def simulate(zf, years, fake_per_year=0.0, S0=1.0, record_every=None):
    """Exact per-block recurrence, evaluated in day-sized chunks with the per-block
    multiplier compounded exactly (z is held constant within a day)."""
    blocks_per_day = N // 365 if N % 365 == 0 else None
    S = S0
    days = int(round(years * 365))
    bpd = N / 365  # 1440
    path = [(0.0, S)]
    tot = dict(floor=0.0, settle_issue=0.0, payee=0.0, burn=0.0, fee=0.0)
    f = fake_per_year / N  # extra self-settled coins per block (absolute)
    for d in range(days):
        t = d / 365
        v = vy(zf(t)) / N            # per-block turnover fraction
        g = EPS / N - (DELTA + PHI) * v   # per-block growth multiplier - 1
        n = int(bpd)
        m = (1 + g) ** n
        # totals (exact geometric sums of the per-block flows)
        geo = (m - 1) / g if g != 0 else n
        Ssum = S * geo - (DELTA * f) * ((geo - n) / g if g != 0 else 0)   # sum of S_h over the day
        X = v * Ssum + f * n
        tot["floor"] += EPS / N * Ssum
        tot["settle_issue"] += ALPHA * X
        tot["payee"] += (1 - B) * X
        tot["burn"] += B * X + PHI * v * Ssum
        tot["fee"] += PHI * v * Ssum
        S = m * S - DELTA * f * geo
        if record_every and (d + 1) % record_every == 0:
            path.append(((d + 1) / 365, S))
    return S, tot, path

def exact_discrete(z, years):  # A1 T8 formula (1 + a/N)^(N*Y), a = eps - (delta+phi) v_y
    a = EPS - (DELTA + PHI) * vy(z)
    return (1 + a / N) ** (N * years)

def main(out):
    os.makedirs(out, exist_ok=True)
    astra_t8 = {"low": (1.015113, 1.161834, 2.117000), "medium": (1.0, 1.0, 1.0), "high": (0.970446, 0.740818, 0.223130)}
    lines = ["| scenario | v_y | years | S/S0 (block sim) | A1 T8 predicted | match (6 dp) | issued/S0 | burned/S0 | operator receipts/S0 |",
             "|---|---|---|---|---|---|---|---|---|"]
    res = {}
    allmatch = True
    for name, zf in SCEN.items():
        for i, yrs in enumerate((1, 10, 50)):
            S, tot, _ = simulate(zf, yrs)
            pred = astra_t8.get(name, (None,) * 3)[i]
            ok = "n/a" if pred is None else ("yes" if abs(round(S, 6) - pred) < 1.5e-6 else "NO")
            if ok == "NO":
                allmatch = False
            issued = tot["floor"] + tot["settle_issue"]
            ops = tot["floor"] + tot["settle_issue"] + tot["payee"]
            res[f"{name}_{yrs}"] = dict(S=S, predicted=pred, **tot)
            lines.append(f"| {name} | {vy(zf(0)):.3f}{'→'+format(vy(zf(50)),'.2f') if name=='adoption' else ''} | {yrs} | {S:.6f} | {pred if pred is not None else '-'} | {ok} | {issued:.4f} | {tot['burn']:.4f} | {ops:.4f} |")
    # usage threshold: supply shrinks iff v_y > eps/(delta+phi)
    v_star = EPS / (DELTA + PHI)
    # fake traffic: medium usage, attacker self-settles 10% of S0 per year for 10 years
    S_base, _, _ = simulate(SCEN["medium"], 10)
    S_fake, _, _ = simulate(SCEN["medium"], 10, fake_per_year=0.10)
    attacker_loss = DELTA * 0.10 * 10
    # naive contrast: issuance per settled value alpha' = 0.05 > b = 0.03 -> profit per fake coin = alpha'-b
    lines += ["", f"Shrink threshold: supply falls iff annual turnover v_y > eps/(b - alpha + phi) = {v_star:.3f}",
              f"Fake traffic (medium usage, attacker self-settles 0.10*S0 per year for 10 y): S_10 = {S_base:.6f} -> {S_fake:.6f} (delta {S_fake-S_base:+.6f} S0); attacker principal loss {attacker_loss:.4f} S0 = (b - alpha) x volume, before fees",
              f"All nine A1 T8 entries reproduced to 6 dp: {allmatch}"]
    summary = dict(params=dict(eps=EPS, b=B, alpha=ALPHA, phi=PHI, N=N), v_star=v_star, all_t8_match=allmatch,
                   fake=dict(S_base=S_base, S_fake=S_fake, attacker_principal_loss=attacker_loss), table=res)
    json.dump(summary, open(os.path.join(out, "summary.json"), "w"), indent=2)
    open(os.path.join(out, "table.md"), "w").write("\n".join(lines) + "\n")
    print("\n".join(lines))
    # 50-year paths for the chart
    paths = {name: simulate(zf, 50, record_every=73)[2] for name, zf in SCEN.items()}
    svg(out, paths)
    return allmatch

def svg(out, paths):
    W, Hh, pad = 760, 380, 56
    colors = {"low": "#2a7ab9", "medium": "#3a9a5b", "high": "#c4492f", "adoption": "#8a5cc2"}
    ymax = max(max(s for _, s in p) for p in paths.values()) * 1.08
    X = lambda t: pad + (W - 2 * pad) * t / 50
    Y = lambda s: Hh - pad - (Hh - 2 * pad) * s / ymax
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{Hh}" font-family="sans-serif" font-size="12">',
         f'<rect width="{W}" height="{Hh}" fill="white"/>',
         f'<text x="{W/2}" y="22" text-anchor="middle" font-size="14">SRN supply S(t)/S0, 50 years (eps=2%, b=3%, alpha=1%, fee burn 0.5% of settled value)</text>']
    for k in range(6):
        yv = ymax * k / 5
        o.append(f'<line x1="{pad}" y1="{Y(yv):.1f}" x2="{W-pad}" y2="{Y(yv):.1f}" stroke="#eee"/><text x="{pad-6}" y="{Y(yv)+4:.1f}" text-anchor="end">{yv:.2f}</text>')
    for yr in range(0, 51, 10):
        o.append(f'<text x="{X(yr):.1f}" y="{Hh-pad+16}" text-anchor="middle">{yr} y</text>')
    o.append(f'<line x1="{pad}" y1="{Hh-pad}" x2="{W-pad}" y2="{Hh-pad}" stroke="#444"/>')
    for name, p in paths.items():
        o.append(f'<polyline fill="none" stroke="{colors[name]}" stroke-width="2" points="{" ".join(f"{X(t):.1f},{Y(s):.1f}" for t, s in p)}"/>')
        o.append(f'<text x="{W-pad+4}" y="{Y(p[-1][1])+4:.1f}" fill="{colors[name]}">{name}</text>')
    o.append("</svg>")
    open(os.path.join(out, "supply.svg"), "w").write("\n".join(o))

if __name__ == "__main__":
    ok = main(sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "out"))
    sys.exit(0 if ok else 1)
