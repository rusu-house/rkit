"""1 試行の作業場所と、eval の run に渡す道具。"""
import json
from pathlib import Path

from runner import claude, sandbox


class Plumbing(Exception):
    """モデルの失敗ではなく、実行環境の失敗。採点せず errors.jsonl に記録する。retry なら間隔を空けて試し直す。"""

    def __init__(self, kind, detail, retry=False):
        super().__init__(f"{kind}: {detail}")
        self.kind, self.detail, self.retry = kind, detail, retry


class Trial:
    def __init__(self, work, plugin, arm, model):
        self.work, self.plugin, self.arm, self.model = Path(work), Path(plugin), arm, model
        self.state = self.work / "rkit-state"
        self.state.mkdir(parents=True, exist_ok=True)
        self.trace, self.usage, self.cost_usd, self.latency_s = [], {}, 0.0, 0.0
        self.models, self.tool_calls, self.usage_partial, self.turn_cap_hit = set(), 0, False, False

    def env(self, extra=None):
        return {**sandbox.child_env(self.work), **(extra or {})}

    def claude(self, prompt, cwd, *, env=None, max_turns=12, timeout=420, tools=claude.TOOLS, mcp=None, stop=None):
        """claude -p を 1 回動かし、summarize の結果に events、stopped、latency_s を足して返す。

        stop(event) が真を返したら打ち切る。制限時間の超過、全体の中断、応答の欠落、
        API エラー、想定外のモデルからの応答があった場合は Plumbing を送出する。
        """
        cmd = claude.command(self.plugin, self.work, self.model, max_turns, tools, mcp)
        events, stopped_at, elapsed, timed_out = claude.launch(cmd, prompt, cwd, self.env(env), self.work, timeout, stop)
        s = claude.summarize(events)
        self._account(prompt, cwd, s, stopped_at if stopped_at is not None else elapsed)
        if timed_out:
            raise Plumbing("timeout", f"{timeout}s を超えた")
        if claude.STOPPED.is_set():
            raise Plumbing("interrupted", "評価を中断しました")
        result = s["result"]
        if stopped_at is None and (result is None or (result.get("is_error") and result.get("subtype") != "error_max_turns")):
            detail = json.dumps(result, ensure_ascii=False) if result else (self.work / "stderr.txt").read_text()
            raise Plumbing("serving", detail[:2000], retry=True)
        prefix = claude.model_prefix(self.model)
        if not s["models"] or any(not m.startswith(prefix) for m in s["models"]):
            raise Plumbing("model_mismatch", f"models={s['models']}")
        return {**s, "events": events, "stopped": stopped_at is not None,
                "turn_cap_hit": (result or {}).get("subtype") == "error_max_turns"}

    def _account(self, prompt, cwd, s, latency):
        self.trace += [{"role": "system", "content": f"claude -p --plugin-dir {self.plugin}（作業ツリー: {cwd}）"},
                       {"role": "user", "content": prompt}] + s["turns"]
        for k, v in s["usage"].items():
            self.usage[k] = self.usage.get(k, 0) + v
        self.cost_usd = None if self.cost_usd is None or s["cost_usd"] is None else self.cost_usd + s["cost_usd"]
        self.latency_s += latency
        self.models |= set(s["models"])
        self.tool_calls += s["tool_calls"]
        self.usage_partial |= s["usage_partial"]
        self.turn_cap_hit |= (s["result"] or {}).get("subtype") == "error_max_turns"

    def record(self):
        """試行の使用量と、採点とは別に残す実行の様子。"""
        return {"usage": self.usage, "usage_partial": self.usage_partial, "cost_usd": self.cost_usd,
                "latency_s": round(self.latency_s, 1), "models": sorted(self.models), "tool_calls": self.tool_calls,
                "turn_cap_hit": self.turn_cap_hit}
