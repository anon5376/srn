"""Offline A8 sizing model for honest enrollment and loss of current replicas."""

from fractions import Fraction
from math import ceil, comb, log, log1p, sqrt
import random


POPULATIONS = (100, 10_000, 1_000_000)
TRIALS = 100_000
SEED = 168


def replica_miss(population, unavailable, copies):
    """All covered copies fall in a uniform, fixed-size outage."""
    return Fraction(comb(unavailable, copies), comb(population, copies))


def sample_misses(population, unavailable, copies):
    rng = random.Random(SEED + population)
    nodes = range(population)
    misses = 0
    for _ in range(TRIALS):
        holders = rng.sample(nodes, copies)
        if all(holder < unavailable for holder in holders):
            misses += 1
    return misses


def enrollment_p95(bits):
    return ceil(log(0.05) / log1p(-2.0 ** -bits))


def main():
    print("Honest enrollment | bits | mean hashes | p95 hashes | hashes/s for a 5 s p95")
    for bits in (16, 20, 24):
        p95 = enrollment_p95(bits)
        print(f"{bits:2} {2**bits:12,d} {p95:12,d} {ceil(p95 / 5):12,d}")

    copies = 8
    shared_outage = Fraction(1, 100)
    print(f"\n{copies} covered current copies, exactly half the population unavailable")
    print(f"{TRIALS:,} trials per row, seed {SEED} + population")
    print("population | exact miss % | observed misses | observed % | deviation (SE) | with 1% shared outage %")
    for population in POPULATIONS:
        unavailable = population // 2
        miss = replica_miss(population, unavailable, copies)
        observed = sample_misses(population, unavailable, copies)
        sd = sqrt(TRIALS * miss * (1 - miss))
        z = (observed - TRIALS * float(miss)) / sd
        combined = shared_outage + (1 - shared_outage) * miss
        print(f"{population:9,d} {float(miss):13.6%} {observed:10,d} "
              f"{observed / TRIALS:13.6%} {z:8.2f} {float(combined):15.6%}")

    budget = Fraction(1, 1000)
    domain_failure = Fraction(1, 2)
    needed = ceil(log(budget) / log(domain_failure))
    print(f"\nIndependent domains, half unavailable on average | miss budget {float(budget):.1%}")
    for domains in (1, 4, copies, needed):
        print(f"{domains:2} covered domains: {float(domain_failure ** domains):.8%} miss")

    alpha, rpc_seconds, rounds = 3, 3, 8
    print("\nFull lookup round | width | RPC waves | nominal RPC seconds | max peer attempts across rounds")
    for width in (copies, needed):
        waves = ceil(width / alpha)
        print(f"{width:2} {waves:3} {waves * rpc_seconds:3} {rounds * width:3}")
    print(f"Growth in full-round requests and remote write targets: {needed / copies - 1:.0%}")
    lifetime, skew = 3600, 30
    print(f"v0.2 acceptance window for one signed record: {lifetime + 2 * skew:,} s")


if __name__ == "__main__":
    main()
