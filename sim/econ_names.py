#!/usr/bin/env python3
"""SRN supply with the Names v0.2 rent burn (spec/economics.md E5/E6). Standard library only.

Names v0.2 burns a rent fixed in atoms of the genesis supply S0
(F(L) = ceil(S0 / 10^min(8, L+3)) per name per year), so the yearly name burn
B is a constant number of coins, not a share of supply. Per block:

    S_{h+1} = (1 + g) S_h - B/N,   g = eps/N - (delta + phi) v / N

with the same rules and usage scenarios as sim/econ.py. Over a day with z held
constant this is evaluated exactly: S_n = m S - (B/N)(m - 1)/g, m = (1 + g)^n
(S - n B/N when g = 0). beta0 = B/S0 is the name-burn share at S = S0; the
council's example, 10^6 names of length >= 5, gives beta0 = 1 %/yr.

The model holds name demand constant in names (not in coins). If S would reach
0 the run stops and reports the year: it means the constant-demand assumption
fails (rent is paid voluntarily from balances, so the chain itself cannot burn
coins that do not exist; E4 is unaffected).
"""
import math, os, sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from econ import EPS, PHI, DELTA, N, SCEN, vy  # noqa: E402


def simulate(zf, years, beta0):
    S, B = 1.0, beta0
    bpd = N // 365  # 1440 blocks a day at N = 525,600
    for d in range(int(round(years * 365))):
        g = EPS / N - (DELTA + PHI) * vy(zf(d / 365)) / N
        m = (1 + g) ** bpd
        S = m * S - (B / N) * ((m - 1) / g if g != 0 else bpd)
        if S <= 0:
            return 0.0, (d + 1) / 365
    return S, None


def closed_form(a0, years, beta0):  # continuous dS/dt = a0 S - B
    if a0 == 0:
        return 1 - beta0 * years
    return beta0 / a0 + (1 - beta0 / a0) * math.exp(a0 * years)


def main(out):
    lines = ["| scenario | v_y | beta0 (name burn / S0 per yr) | 1 y | 10 y | 50 y | continuous check (50 y, constant v_y) |",
             "|---|---|---|---|---|---|---|"]
    for beta0 in (0.0, 0.001, 0.01):
        for name, zf in SCEN.items():
            cells = []
            for yrs in (1, 10, 50):
                S, zero = simulate(zf, yrs, beta0)
                cells.append(f"0 at {zero:.1f} y" if zero else f"{S:.6f}")
            if name == "adoption":
                cf = "-"
            else:
                c = closed_form(EPS - (DELTA + PHI) * vy(zf(0)), 50, beta0)
                cf = f"{c:.6f}" if c > 0 else "hits 0"
            vys = f"{vy(zf(0)):.3f}" + (f"→{vy(zf(50)):.2f}" if name == "adoption" else "")
            lines.append(f"| {name} | {vys} | {beta0:.3f} | " + " | ".join(cells) + f" | {cf} |")
    lines += ["", "beta0 = 0 reproduces the E6 table (sim/econ.py). Rows that reach 0 mean constant name demand in names is impossible there: holders must drop names first."]
    os.makedirs(out, exist_ok=True)
    open(os.path.join(out, "names-table.md"), "w").write("\n".join(lines) + "\n")
    print("\n".join(lines))


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "out"))
