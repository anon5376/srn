"""Reproduce A8's policy arithmetic, proof sizes and honest-witness availability."""

import json
import math
import random
from fractions import Fraction


SPACING_SECONDS = 120
TIP_AGE_SECONDS = 1_800
CONFIRMATIONS = 69
RATE = Fraction(1, 2)
SAMPLES = 100_000
SEED = 8


def show_work_floors():
    print("Anchor-block work units at production spacing")
    print("hours  implementation  protocol  council")
    for hours in (6, 24):
        expected = hours * 3_600 // SPACING_SECONDS
        implementation = max(0, math.floor(RATE * expected) - CONFIRMATIONS)
        protocol = max(0, RATE * (expected - CONFIRMATIONS))
        print(f"{hours:5d}  {implementation:14d}  {float(protocol):8.1f}"
              f"  {float(RATE * expected):7.1f}")


def show_proof_sizes():
    levels = 256
    digest_bytes = 32
    bitmap_bytes = levels // 8
    # Hash.MarshalJSON uses quoted hex. This array measures only the siblings.
    sibling_array = json.dumps(["ab" * digest_bytes] * levels, separators=(",", ":"))
    print(f"Maximum path bytes (bitmap and digests): {bitmap_bytes + levels * digest_bytes}")
    print(f"Maximum compact JSON sibling array bytes: {len(sibling_array.encode('ascii'))}")
    print("Other independent keys  mean siblings  mean raw path bytes")
    for other_keys in (10_000, 100_000_000):
        mean = sum(-math.expm1(other_keys * math.log1p(-2.0 ** (-depth - 1)))
                   for depth in range(levels))
        print(f"{other_keys:22,d}  {mean:13.3f}  {bitmap_bytes + digest_bytes * mean:19.1f}")


def show_honest_availability():
    stale = math.exp(-TIP_AGE_SECONDS / SPACING_SECONDS)
    polls_per_day = 86_400 // TIP_AGE_SECONDS
    daily = -math.expm1(polls_per_day * math.log1p(-stale))
    print(f"Honest stale probability at one fixed poll: {stale:.8g}")
    print(f"Any stale result across {polls_per_day} disjoint polls: {daily:.8g}")

    rng = random.Random(SEED)
    next_blocks = [rng.expovariate(1 / SPACING_SECONDS) for _ in range(SAMPLES)]
    print(f"Honest tip disagreements, {SAMPLES:,} independent lookups, seed {SEED}")
    print("observation gap (s)  disagreements  simulated  analytic")
    for gap in (1, 5, 15):
        count = sum(wait <= gap for wait in next_blocks)
        observed = count / SAMPLES
        expected = -math.expm1(-gap / SPACING_SECONDS)
        print(f"{gap:19d}  {count:13d}  {observed:8.3%}  {expected:8.3%}")
        standard_error = math.sqrt(expected * (1 - expected) / SAMPLES)
        if abs(observed - expected) > 5 * standard_error:
            raise SystemExit(f"Honest sample at {gap}s differs by more than five standard errors")


def show_daily_budget():
    goal = 2 ** -20
    print(f"Three daily risk allocations of 2^-22: {3 * 2 ** -22:.8g} (goal {goal:.8g})")
    days = math.ceil(math.log(0.05) / math.log1p(-goal))
    print(f"Independent zero-failure days for a one-sided 95% upper limit of 2^-20: {days:,}")


if __name__ == "__main__":
    show_work_floors()
    show_proof_sizes()
    show_honest_availability()
    show_daily_budget()
