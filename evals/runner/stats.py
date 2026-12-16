"""合格率の信頼区間と、条件の差の判定。"""
import math
import random
from fractions import Fraction

Z = 1.96
ITERATIONS = 2000
ERROR_LIMIT = 0.1
MIN_CASES = 10
HEADROOM = 0.95


def wilson(k, n):
    if n == 0:
        return None
    p = k / n
    d = 1 + Z * Z / n
    c = (p + Z * Z / (2 * n)) / d
    h = Z * math.sqrt(p * (1 - p) / n + Z * Z / (4 * n * n)) / d
    return p, c - h, c + h


def paired(base, other):
    """{case: {rep: bool}} を 2 条件分受け取り、両方で採点できた回だけを残した {case: (base の列, other の列)} を返す。"""
    out = {}
    for case in sorted(set(base) & set(other)):
        reps = sorted(set(base[case]) & set(other[case]))
        if reps:
            out[case] = ([base[case][r] for r in reps], [other[case][r] for r in reps])
    return out


def paired_diff(base, other, seed=0):
    """{case: {rep: bool}} を 2 条件分受け取り、合格率の差（other - base）、95% 区間、ケース数を返す。

    両方の条件で採点できた回だけを対にし、ケースを単位にブートストラップする。
    差と区間は分数で正確に求め、丸めの誤差で 0 の区間を改善や悪化と判定しないようにする。
    """
    pairs = paired(base, other)
    if not pairs:
        return None
    diffs = [Fraction(sum(o), len(o)) - Fraction(sum(b), len(b)) for b, o in pairs.values()]
    rng = random.Random(seed)
    means = sorted(sum(rng.choice(diffs) for _ in diffs) / len(diffs) for _ in range(ITERATIONS))
    return sum(diffs) / len(diffs), means[int(ITERATIONS * 0.025)], means[int(ITERATIONS * 0.975) - 1], len(pairs)


def verdict(diff, error_rates):
    if diff is None:
        return "判定不能（比べられるケースが無い）"
    if any(r > ERROR_LIMIT for r in error_rates):
        return "判定不能（実行環境の失敗が多い）"
    _, lo, hi, n = diff
    if n < MIN_CASES:
        return f"判定不能（比べられるケースが {n} 件で、{MIN_CASES} 件に満たない）"
    if lo > 0:
        return "改善"
    if hi < 0:
        return "悪化"
    return "差なし"
