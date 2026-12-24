"""Compare worker plan with an independent search. No model calls or actual dispatch."""
from argparse import ArgumentParser
from collections import Counter
from functools import lru_cache
from itertools import combinations
import json
from pathlib import Path
import random
import subprocess
from tempfile import TemporaryDirectory

GROUPS = ("tiny", "independent", "mixed", "shared", "critical", "chain")


def inputs(seed, count):
    rng = random.Random(seed)
    for group in GROUPS:
        accepted = 0
        while accepted < count:
            size = rng.randint(3, 8)
            costs = [rng.randrange(1, 11)*5 if group == "tiny" else rng.randrange(1, 31)*30
                     for _ in range(size)]
            start, merge = rng.choice([10, 30, 90]), rng.choice([10, 30, 60])
            limit = rng.choice([2, 3, 4])
            tasks = []
            for i, seconds in enumerate(costs):
                task = dict(id=str(i), seconds=seconds, resources=[])
                if group in ("mixed", "critical") and i and rng.random() < .63:
                    n = rng.randint(1, min(2, i))
                    task["after"] = [str(k) for k in sorted(rng.sample(range(i), n))]
                if group == "chain" and i:
                    task["after"] = [str(i-1)]
                if group in ("mixed", "shared"):
                    task["resources"] = [rng.choice(["lib", "lib/io", "lib/log", "report", "ui", "test"])]
                tasks.append(task)
            if group in ("mixed", "critical") and not any(t.get("after") for t in tasks):
                continue
            if group in ("mixed", "shared") and compatible(tasks):
                continue
            accepted += 1
            yield group, dict(tasks=tasks, limit=limit, startup_seconds=start, merge_seconds=merge)


def compatible(group):
    return not any(x == y or x.startswith(y+"/") or y.startswith(x+"/")
                   for a, b in combinations(group, 2) for x in a["resources"] for y in b["resources"])


def elapsed(request, local, others):
    finish = [local["seconds"]] + [request["startup_seconds"]+x["seconds"] for x in others]
    return max(finish)+len(others)*request["merge_seconds"]


def optimum(request):
    tasks = {x["id"]: x for x in request["tasks"]}

    @lru_cache(None)
    def search(remaining):
        if not remaining:
            return 0, 0
        ready = [tasks[i] for i in remaining if remaining.isdisjoint(tasks[i].get("after", []))]
        best = None
        for n in range(1, min(request["limit"], len(ready))+1):
            for group in combinations(ready, n):
                if not compatible(group):
                    continue
                tail, extra = search(remaining.difference(x["id"] for x in group))
                duration = min(elapsed(request, local, [x for x in group if x is not local]) for local in group)
                candidate = duration+tail, extra+n-1
                if best is None or candidate < best:
                    best = candidate
        if best is None:
            raise ValueError("invalid generated dependencies")
        return best

    result = search(frozenset(tasks))
    search.cache_clear()
    return result


def observed(binary, home, request):
    env = dict(HOME=str(home), PATH="/usr/bin:/bin", RKIT_STATE_DIR=str(home/"state"))
    result = subprocess.run([binary, "worker", "plan", "-"], input=json.dumps(request), text=True,
                            cwd=home, env=env, capture_output=True, timeout=15, check=True)
    data = json.loads(result.stdout)
    tasks = {x["id"]: x for x in request["tasks"]}
    done, seconds, extra = set(), 0, 0
    for wave in data["waves"]:
        ids = [wave["local"], *wave["parallel"]]
        group = [tasks[i] for i in ids]
        if (len(ids) > request["limit"] or len(set(ids)) != len(ids) or not done.isdisjoint(ids)
                or not all(done.issuperset(x.get("after", [])) for x in group) or not compatible(group)):
            raise ValueError("invalid wave")
        seconds += elapsed(request, group[0], group[1:])
        extra += len(group)-1
        done.update(ids)
    if done != set(tasks) or (seconds, extra) != (data["estimated_seconds"], data["extra_agents"]):
        raise ValueError("invalid estimate")
    return seconds, extra


def measure(before, after, seed, count):
    groups = {g: Counter() for g in (*GROUPS, "total")}
    with TemporaryDirectory() as td:
        home = Path(td).resolve()
        for key, request in inputs(seed, count):
            first = observed(before, home, request)
            last = observed(after, home, request)
            target = optimum(request)
            if min(first, last) < target:
                raise ValueError("impossible estimate")
            for group in (key, "total"):
                groups[group].update(n=1, before_optimal=first == target, after_optimal=last == target,
                                     before_seconds=first[0], after_seconds=last[0], shorter=last[0] < first[0],
                                     longer=last[0] > first[0], fewer=last[1] < first[1], more=last[1] > first[1],
                                     equal_but_fewer=last[0] == first[0] and last[1] < first[1])
    return groups


if __name__ == "__main__":
    parser = ArgumentParser(description=__doc__)
    for name in ("before", "after"):
        parser.add_argument("--"+name, required=True, type=lambda v: Path(v).resolve())
    parser.add_argument("--seed", type=int, default=99521)
    parser.add_argument("--count", type=int, default=400, help="Number per group")
    args = parser.parse_args()
    if args.count < 1:
        parser.error("count must be positive")
    print(json.dumps(measure(**vars(args)), indent=2))
