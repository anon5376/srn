#!/usr/bin/env python3
"""Reproduce Astra A8's name-rent figures. Run from any directory. Stdlib only."""

from fractions import Fraction
from math import ceil, exp, expm1, isclose, log1p


YEAR = 525_600
COUNCIL_YEAR = 262_800
EPS = Fraction(2, 100)
BURN = Fraction(3, 100)
ISSUE = Fraction(1, 100)
BASE_SHARE = Fraction(5, 1000)
TURNOVER = 2
GENESIS = 10**12                  # illustrative atom denomination
NAMES = 10**6
RESERVE_SHARE = Fraction(1, 10)
BID_RATE = Fraction(1, 100)
RELEASE = 20_160                  # council's 120-second calendar
PREMIUM_MULT = 100


def ceil_div(amount, divisor):
    return -(-amount // divisor)


def tier_fee(genesis, length):
    return ceil_div(genesis, 10 ** min(8, length + 3))


def premium(fee, age):
    return ceil_div(PREMIUM_MULT * fee * max(RELEASE - age, 0), RELEASE)


def reward(supply, blocks_per_year=YEAR):
    if supply == 0:
        return 0
    return max(1, int(EPS * supply / blocks_per_year))


def tail(genesis):
    return max(1, ceil(EPS * genesis / YEAR))


def renewal(genesis, length, funded_bid=0):
    return max(tier_fee(genesis, length), ceil(BID_RATE * funded_bid))


def reserve_after(genesis, activation_parent, active_blocks):
    target = ceil(RESERVE_SHARE * genesis)
    start = min(target, activation_parent)
    return min(target, start + active_blocks * max(1, tail(genesis) // 2))


def block(supply, genesis, ordinary_burn, name_burn, reserve):
    """Candidate's net burns are in atoms. None means the block is inadmissible."""
    drain = ordinary_burn + name_burn
    if drain > supply:
        return None
    successor = supply + max(reward(supply), tail(genesis)) - drain
    return successor if successor >= reserve else None


def affine(start, rate, drain, steps):
    """n blocks of s'=(1+rate)s-drain, including the zero-rate limit."""
    if rate == 0:
        return start - steps * drain
    change = expm1(steps * log1p(rate))
    return start * (1 + change) - drain * change / rate


def first_cohort_failure(annual_multiplier, annual_due, at_start):
    supply = 1.0
    for installment in range(1, 101):
        if not at_start:
            supply *= annual_multiplier
        if supply < annual_due:
            when = installment - 1 if at_start else installment
            return installment, when, supply
        supply -= annual_due
        if at_start:
            supply *= annual_multiplier
    raise AssertionError("the reference cohort should fail within the horizon")


def legacy():
    fee = tier_fee(GENESIS, 5)
    beta = Fraction(NAMES * fee, GENESIS)
    k = (BURN - ISSUE + BASE_SHARE) * TURNOVER
    a = EPS - k
    rate = float(a / YEAR)
    per_block = float(beta / YEAR)
    t_cont = -log1p(-float(a / beta)) / float(a)
    # q**h = B/(B-a*S0) at zero, with initial supply normalized to one.
    h_zero = -log1p(-float(a / beta)) / log1p(rate)
    first_block = ceil(h_zero)
    day_blocks = YEAR // 365
    first_day = ceil(first_block / day_blocks)
    assert affine(1, rate, per_block, first_block - 1) > 0
    assert affine(1, rate, per_block, first_block) <= 0
    assert abs(first_block / YEAR - t_cont) < 1e-5
    assert 0 <= first_day / 365 - first_block / YEAR < 1 / 365

    print(f"Genesis {GENESIS:,} atoms | {NAMES:,} long renewals at {fee:,} atoms.")
    print(f"b={float(BURN):.1%}, alpha={float(ISSUE):.1%}, eps={float(EPS):.1%}, "
          f"phi={float(BASE_SHARE):.1%}, turnover={TURNOVER}/yr | "
          f"a={float(a):.1%}/yr, B/S0={float(beta):.1%}/yr.")
    print(f"Zero crossing | continuous {t_cont:.9f} y | block {first_block:,} "
          f"({first_block / YEAR:.9f} y) | day {first_day:,} ({first_day / 365:.9f} y).")
    print(f"Threshold without rent {float(EPS / (BURN - ISSUE + BASE_SHARE)):g}/yr | "
          f"with reference rent at genesis {float((EPS - beta) / (BURN - ISSUE + BASE_SHARE)):g}/yr.")
    no_fee_rate = EPS - (BURN - ISSUE) * TURNOVER
    no_fee_zero = -log1p(-float(no_fee_rate / beta)) / float(no_fee_rate)
    print(f"Zero base-fee burn at the same turnover and rent | continuous crossing {no_fee_zero:.6f} y.")
    print("Year | legacy, no rent | legacy, fixed rent | proposed, fixed rent (all S/S0)")
    for years in (1, 10, 50):
        n = years * YEAR
        old = affine(1, rate, per_block, n)
        new = affine(1, -float(k / YEAR), float((beta - EPS) / YEAR), n)
        # Independent continuous limit for the nominal-tail branch.
        equilibrium = float((EPS - beta) / k)
        assert abs(new - (equilibrium + (1 - equilibrium) * exp(-float(k) * years))) < 1e-7
        fixed = f"{old:.6f}" if old > 0 else "infeasible"
        print(f"{years:4d} | {affine(1, rate, 0, n):.6f} | {fixed} | {new:.6f}")
    print(f"High-use equilibrium {equilibrium:.1%} S0 | reserve {float(RESERVE_SHARE):.1%} S0 | "
          f"fixed annual rent at reserve {float(beta / RESERVE_SHARE):.1%} of stock.")
    print(f"Annual floor issuance at equilibrium {float(EPS) / equilibrium:.1%} of current stock.")
    for label, early in (("start", True), ("end", False)):
        result = first_cohort_failure(exp(YEAR * log1p(rate)), float(beta), early)
        installment, when, available = result
        print(f"Annual {label} | installment {installment} first unfunded at t={when} y | "
              f"available {available:.9f} S0 before {float(beta):.2f} S0 due.")
    # Pulse formula, all three signs of a, and the unstable positive-rate threshold.
    for step in (-0.01, 0, 0.01):
        expected = 1.0
        for _ in range(12):
            expected = (1 + step) * expected - 0.01
        assert isclose(affine(1, step, 0.01, 12), expected, abs_tol=1e-14)
    assert affine(2, .01, .01, 12) > 2 and affine(.5, .01, .01, 12) < .5


def counterexamples():
    lo = 100_000_000
    hi = lo + 1
    for year in (COUNCIL_YEAR, YEAR):
        def successor(s):
            return s + reward(s, year) - 2 * tier_fee(s, 5)
        assert successor(hi) == successor(lo) - 1
        print(f"Naive index N={year:,} | parents {lo:,}/{hi:,}, "
              f"floor {reward(lo, year)}/{reward(hi, year)}, "
              f"two-name burn {2*tier_fee(lo, 5)}/{2*tier_fee(hi, 5)}, "
              f"children {successor(lo):,}/{successor(hi):,}.")
    print(f"Nonaligned genesis {hi:,} | {NAMES:,} long renewals cost "
          f"{NAMES*tier_fee(hi, 5):,} atoms ({NAMES*tier_fee(hi, 5)/hi:.6%} of genesis).")
    assert lo - tier_fee(lo, 5) == hi - tier_fee(hi, 5)  # sequential indexing can tie
    print(f"Sequential first renewal leaves both stocks at {lo-tier_fee(lo, 5):,}.")
    # Exact E3: a fixed face cannot burn less when fragmented.
    spread = BURN - ISSUE
    assert all(ceil(spread * x) + ceil(spread * y) >= ceil(spread * (x + y))
               for x in range(51) for y in range(51))


def integer_schedule():
    """Compare direct atomic updates with a discounted sum of the same dated flows."""
    start = 100_000_001
    fee = tier_fee(start, 5)
    events = (
        (17, (1, 49), 2 * fee),
        (13, (101,), fee + premium(fee, RELEASE // 2)),
        (0, (), 0),
        (19, (50,), fee),
    )
    supply = start
    discounted = Fraction(start)
    e = EPS / YEAR
    for h, (base_fee, claims, rent) in enumerate(events, start=1):
        spread = BURN - ISSUE
        settlement = sum(ceil(spread * x) for x in claims)
        drain = base_fee + settlement + rent
        mint = reward(supply)
        error = mint - e * supply - (settlement - spread * sum(claims))
        discounted += (error - spread * sum(claims) - base_fee - rent) / (1 + e) ** h
        assert 0 <= drain <= supply
        supply += mint - drain
        assert (1 + e) ** h * discounted == supply
    print(f"Four-block integer schedule closes at {supply:,} atoms by both calculations.")


def proposed():
    target = ceil(RESERVE_SHARE * GENESIS)
    minimum = tail(GENESIS)
    grant = reward(GENESIS, YEAR)
    print(f"Tail {minimum:,} atoms/block | old genesis floor {grant:,} | "
          f"target {target:,} atoms | recovery step {max(1, minimum // 2):,}.")
    bids = (3_000_000, 200_000)
    rents = [renewal(GENESIS, 5, bid) for bid in bids]
    print(f"Long-name cash bids {bids[0]:,}/{bids[1]:,} | rent {rents[0]:,}/{rents[1]:,}, "
          f"total {sum(rents):,} vs {float(BID_RATE):.0%} of bids = {ceil(BID_RATE*sum(bids)):,}.")
    assert sum(rents) >= BID_RATE * sum(bids) and min(rents) >= tier_fee(GENESIS, 5)
    fees = [tier_fee(GENESIS, length) for length in range(1, 6)]
    print("Genesis fee tiers in atoms |", ", ".join(f"{fee:,}" for fee in fees))
    premiums = [premium(fees[-1], age) for age in (0, RELEASE // 2, RELEASE)]
    print(f"Long-name release premium at ages 0/{RELEASE//2:,}/{RELEASE:,} | "
          + "/".join(f"{p:,}" for p in premiums) + " atoms.")
    assert premiums == [100 * fees[-1], 50 * fees[-1], 0]
    assert block(target, GENESIS, minimum, 0, target) == target
    assert block(target, GENESIS, minimum + 1, 0, target) is None
    assert block(target, GENESIS, 0, minimum + 1, target) is None
    assert block(target, GENESIS, minimum + 1, 0, 0) == target - 1
    # The candidate recovers from a low fork parent with an empty block each step.
    low_parent = target - 2 * (minimum // 2)
    for j in range(1, 4):
        previous = reserve_after(GENESIS, low_parent, j - 1)
        reserve = reserve_after(GENESIS, low_parent, j)
        assert block(previous, GENESIS, 0, 0, reserve) >= reserve
    assert reserve_after(GENESIS, low_parent, 2) == target
    for low in (target + sum(rents), GENESIS, (minimum + 1) * YEAR * 50 - 1):
        for gap in (0, 1, 2, 11):
            for extra in (0, 1, 3):
                clean = block(low + gap, GENESIS, 20, sum(rents), target)
                wash = block(low, GENESIS, 20 + extra, sum(rents), target)
                assert wash is not None and clean is not None
                assert clean - wash >= gap + extra
    # Alternative indexed burn capped at half the floor for fixed gross obligations.
    for mint in range(1, 65):
        for gross in range(65):
            retained = mint - min(gross, mint // 2)
            assert mint + 1 - min(gross, (mint + 1) // 2) >= retained
    print("Checked reserve at equality and one atom below, empty-block recovery, "
          "E2 order, E3 splitting and the alternative burn cap.")


if __name__ == "__main__":
    legacy()
    counterexamples()
    integer_schedule()
    proposed()
