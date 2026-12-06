"""SRN A8. Run with python3 sim/asert_a8.py. Times inside the model are ms."""

import argparse
import json
import math
import random
import statistics


RADIX = 1 << 16
MAX_COUNT = 1 << 256
ANCHOR = MAX_COUNT // 32  # acceptance count, target + 1
SPACING = 120_000
HALF_LIFE = 3_600_000
TRIALS = 1024
SEED = 82026


def factor(f):
    cubic = f * (195766423245049 + f * (971821376 + 5127 * f))
    return RADIX + ((cubic + (1 << 47)) >> 48)


def acceptance(delta, half_life=HALF_LIFE, anchor=ANCHOR):
    exponent = RADIX * abs(delta) // half_life
    whole, fraction = divmod(-exponent if delta < 0 else exponent, RADIX)
    if whole > 300:
        return MAX_COUNT
    if whole < -300:
        return 1
    value = anchor * factor(fraction)
    if whole >= 0:
        count = (value << whole) // RADIX
    else:
        count = value // (RADIX << -whole)
    return min(MAX_COUNT, max(1, count))


class Clock:
    """Independent Poisson cycle-score opportunities and discovery-time stamps."""

    def __init__(self):
        self.now = 0.0
        self.height = 0
        self.stamp = 0
        self.difficulty = 1.0  # anchor acceptance divided by next acceptance
        self.first = None

    def block(self, at):
        self.now = at
        self.height += 1
        self.stamp = max(self.stamp + 1, math.floor(at))
        assert self.stamp <= math.floor(at) + min(120_000, HALF_LIFE // 4)
        self.difficulty = ANCHOR / acceptance(self.stamp - self.height * SPACING)
        if self.first is None:
            self.first = at

    def until(self, end, rate, rng):
        # At a wall-clock boundary the residual exponential hazard is memoryless.
        # The difficulty stays fixed between blocks, including across switches.
        if rate > 0:
            while True:
                at = self.now + rng.expovariate(1) * SPACING * self.difficulty / rate
                if at > end:
                    break
                self.block(at)
        self.now = end


def band_deadline(rate):
    return math.log2(abs(1 / rate - 1) / 0.2)  # half-lives, from equilibrium


def mean_path_crossing(rate):
    clock = Clock()
    while abs(clock.difficulty / rate - 1) > 0.2:
        clock.block(clock.now + SPACING * clock.difficulty / rate)
    return clock.now / HALF_LIFE


def quantile(values, p):
    return sorted(values)[math.ceil(p * len(values)) - 1]


def shocks(rate, rng):
    deadline = band_deadline(rate)
    times = sorted([*range(8), deadline])
    intervals = {time: [] for time in times}
    first = []
    for _ in range(TRIALS):
        clock = Clock()
        for time in times:
            clock.until(time * HALF_LIFE, rate, rng)
            intervals[time].append(clock.difficulty / rate)
        if clock.first is None:
            # Finish a censored first wait after the final observation.
            clock.block(clock.now + rng.expovariate(1) * SPACING * clock.difficulty / rate)
        first.append(clock.first / 1000)
    crossing = mean_path_crossing(rate)
    at_band = intervals[deadline]
    prediction = 1.2 if rate < 1 else 0.8
    assert abs(crossing - deadline) < 0.35
    assert abs(statistics.mean(at_band) - prediction) < 0.12
    assert abs(statistics.mean(first) / (SPACING / 1000 / rate) - 1) < 0.15
    print(f"{rate:g}x | {statistics.mean(first):.1f} | {deadline:.3f} | {crossing:.3f} | "
          f"{statistics.mean(at_band):.3f} | "
          f"{quantile(at_band, .10):.3f}–{quantile(at_band, .90):.3f}")
    return [statistics.mean(intervals[t]) for t in range(8)]


def periodic(rng):
    high, low = [], []
    low_ages, low_interpolated = [], []
    for _ in range(128):
        clock = Clock()
        for cycle in range(12):
            clock.until((2 * cycle + 1) * HALF_LIFE, 10, rng)
            if cycle >= 8:
                high.append(clock.difficulty)
            clock.until((2 * cycle + 2) * HALF_LIFE, 1, rng)
            if cycle >= 8:
                low.append(clock.difficulty)
                age = clock.now - clock.stamp
                low_ages.append(age / 60_000)
                low_interpolated.append(clock.difficulty * 2**(-age / HALF_LIFE))
    low_mean, high_mean = statistics.mean(low), statistics.mean(high)
    print(f"Alternating 10 and 1, one H each. Mean low-end D {low_mean:.3f}, "
          f"high-end D {high_mean:.3f}.")
    for name, observed, fluid in (("low", low_mean, 4), ("high", high_mean, 7)):
        error = observed / fluid - 1
        print(f"  {name}: deviation from fluid {error:+.1%}, "
              f"predeclared ±10% {'met' if abs(error) < .10 else 'missed'}.")
    print(f"  Low-end mean block age {statistics.mean(low_ages):.2f} min, "
          f"mean D interpolated to wall time at fixed height {statistics.mean(low_interpolated):.3f}.")


def outage(rng):
    waits, after = [], []
    for _ in range(TRIALS):
        clock = Clock()
        clock.until(2 * HALF_LIFE, 0, rng)
        assert clock.height == 0 and clock.difficulty == 1
        wait = rng.expovariate(1) * SPACING * clock.difficulty
        clock.block(clock.now + wait)
        waits.append(wait / 1000)
        after.append(1 / clock.difficulty)
    print(f"All off for 2H, then baseline rate. First wait after return: "
          f"mean {statistics.mean(waits):.1f} s, p95 {quantile(waits, .95):.1f} s. "
          f"Mean acceptance after first block: {statistics.mean(after):.3f}x anchor.")


def equilibrium(rng):
    clock = Clock()
    logs = []
    for i in range(41_000):
        clock.block(clock.now + rng.expovariate(1) * SPACING * clock.difficulty)
        if i >= 1000:
            logs.append(math.log(clock.difficulty))
    k = math.log(2) * SPACING / HALF_LIFE
    predicted = math.sqrt(k / (2 - k))
    observed = statistics.pstdev(logs)
    assert abs(observed / predicted - 1) < .15
    print(f"Equilibrium, block sampled. SD(log D) {observed:.4f}, "
          f"linear prediction {predicted:.4f}.")


def vectors():
    # Include opposite signs where floor and truncation disagree, a radix
    # boundary on each side, both saturation shortcuts and a small anchor.
    return [
        dict(anchor=str(anchor), half_life=h, delta=d, count=str(acceptance(d, h, anchor)))
        for anchor in (3, ANCHOR)
        for h in (20_000, HALF_LIFE)
        for d in (-301*h, -h-1, -h, -h+1, -h//3, -1, 0, 1, h//3, h-1, h, h+1, 301*h)
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vectors", action="store_true", help="emit integer cases for the Go parity test")
    if parser.parse_args().vectors:
        print(json.dumps(vectors()))
        return

    print(f"Seed {SEED}, {TRIALS} paths per step, spacing {SPACING//1000}s, "
          f"half-life {HALF_LIFE//60_000}min, anchor 1/32.")
    error = max(abs(factor(f) / (RADIX * 2**(f / RADIX)) - 1) for f in range(RADIX))
    assert error < .0002
    print(f"Cubic max relative error on all {RADIX} fractional grid points: {error:.8f}.")
    print("rate | first wait (s) | fluid band (H) | mean-path band (H) | "
          "mean interval at fluid band / spacing | p10–p90")
    up = shocks(10, random.Random(SEED))
    down = shocks(.1, random.Random(SEED + 1))
    print("Figure 1. Next conditional interval / spacing, sampled at wall-clock times.")
    print("t/H | 10x fluid | 10x simulated | 0.1x fluid | 0.1x simulated")
    for h in range(8):
        print(f"{h} | {1 - .9 * 2**-h:.3f} | {up[h]:.3f} | "
              f"{1 + 9 * 2**-h:.3f} | {down[h]:.3f}")
    print("~~~mermaid\nxychart-beta")
    print('    title "After a 90% loss of mining capacity"')
    print('    x-axis "Hours since loss" [0, 1, 2, 3, 4, 5, 6, 7]')
    print('    y-axis "Next mean interval / 120 seconds" 0 --> 10')
    print("    bar [" + ", ".join(f"{x:.3f}" for x in down) + "]")
    print("    line [" + ", ".join(f"{1+9*2**-h:.3f}" for h in range(8)) + "]\n~~~")
    periodic(random.Random(SEED + 2))
    outage(random.Random(SEED + 3))
    equilibrium(random.Random(SEED + 4))
    print("H (min) | linear SD(log D) | 10x and 0.1x fluid band (hours) | max future factor")
    for minutes in (30, 60, 120, 2880):
        h = minutes * 60_000
        k = math.log(2) * SPACING / h
        print(f"{minutes} | {math.sqrt(k / (2-k)):.4f} | "
              f"{band_deadline(10) * minutes / 60:.2f}, {band_deadline(.1) * minutes / 60:.2f} | "
              f"{2**(min(120_000, h//4)/h):.6f}")
    print(f"At a 1/16 starting score and 20x loss, interval at the easiest target: "
          f"{(MAX_COUNT//16) / acceptance(301*HALF_LIFE) * 20:.2f}x spacing (linear model).")


if __name__ == "__main__":
    main()
