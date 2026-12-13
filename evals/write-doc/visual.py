#!/usr/bin/env python3
"""docs の HTML 出力を表示してスクリーンショットを撮り、Claude と Codex に見た目を独立してレビューさせる。

使い方:
  python3 evals/write-doc/visual.py <round> [--results DIR] [--out DIR] [--capture-only]

  --results  結果の置き場（既定は evals/results/write-doc。環境変数 WRITE_DOC_RESULTS でも差し替えられる）
  --out      スクリーンショットとレビューの置き場（既定は <results>/<round>/visual）

対象は <results>/<round>/outputs/*.md のうち `<main` か `<title>` を含むもの。
  visual/<case>/page.html              表示した HTML（Artifact と同じ土台で包んだもの）
  visual/<case>/<shot>-<scheme>.png    desktop-first / desktop-full / desktop-scrolled / mobile-first / mobile-full × light / dark
  visual/capture.json                  横はみ出し・ページの高さ・読み込めたフォント
  visual/reviews/claude.md, visual/reviews/codex.md
表示には npx キャッシュの playwright-core とシステムの Chrome を使う（PLAYWRIGHT_CORE で場所を指定できる）。
"""
import argparse
import glob
import json
import os
import pathlib
import re
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from run import run_reviewers  # noqa: E402  レビューエージェントの実行方法を run.py とそろえる

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
CASES = os.path.join(HERE, "cases")
TEMPLATE = os.path.join(ROOT, "shared", "skills", "docs", "assets", "doc-page.html")
DEFAULT_RESULTS = os.path.join(ROOT, "evals", "results", "write-doc")

SKELETON_HEAD = """<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<style>
:root { color-scheme: light; padding-top: env(safe-area-inset-top, 0px); padding-bottom: env(safe-area-inset-bottom, 0px); }
body { margin: 0; font: 14px/1.5 system-ui, -apple-system, sans-serif; }
img { max-width: 100%; }
[hidden] { display: none !important; }
</style>
</head>
<body>
"""
SKELETON_TAIL = "\n</body>\n</html>\n"

CAPTURE_JS = r"""
const path = require('path');
const { chromium } = require(process.env.PLAYWRIGHT_CORE);
const jobs = JSON.parse(process.argv[1]);
const SHOTS = [
  { name: 'desktop-first', width: 1280, height: 800, full: false },
  { name: 'desktop-full', width: 1280, height: 800, full: true },
  { name: 'desktop-scrolled', width: 1280, height: 800, full: false, scroll: true },
  { name: 'mobile-first', width: 400, height: 860, full: false },
  { name: 'mobile-full', width: 400, height: 860, full: true },
];
const MAX_HEIGHT = 7800;
const FONT_HOST = /fonts\.(googleapis|gstatic)\.com/;

function proxyFromEnv() {
  const raw = process.env.HTTPS_PROXY || process.env.https_proxy || process.env.HTTP_PROXY || process.env.http_proxy;
  if (!raw) return undefined;
  const u = new URL(raw);
  return { server: `${u.protocol}//${u.host}`, username: decodeURIComponent(u.username), password: decodeURIComponent(u.password) };
}

(async () => {
  const proxy = proxyFromEnv();
  let browser, engine = 'chrome';
  try {
    browser = await chromium.launch({ channel: 'chrome', headless: true, proxy });
  } catch (e) {
    engine = 'chromium';
    browser = await chromium.launch({ headless: true, proxy }).catch(e2 => {
      throw new Error(`Chrome: ${e.message.split('\n')[0]}\nBundled Chromium: ${e2.message.split('\n')[0]}`);
    });
  }
  const report = { engine, cases: [] };
  for (const job of jobs) {
    const fontErrors = new Set();
    const fontsLoaded = new Set();
    const shots = [];
    for (const scheme of ['light', 'dark']) {
      for (const shot of SHOTS) {
        const ctx = await browser.newContext({
          viewport: { width: shot.width, height: shot.height }, colorScheme: scheme, locale: 'ja-JP', deviceScaleFactor: 1,
        });
        const page = await ctx.newPage();
        page.on('requestfailed', r => { if (FONT_HOST.test(r.url())) fontErrors.add(`${r.failure()?.errorText} ${r.url()}`); });
        page.on('response', r => { if (FONT_HOST.test(r.url()) && r.status() >= 400) fontErrors.add(`HTTP ${r.status()} ${r.url()}`); });
        await page.goto(job.url, { waitUntil: 'load', timeout: 30000 }).catch(e => fontErrors.add(`load: ${e.message.split('\n')[0]}`));
        await Promise.race([page.evaluate(() => document.fonts.ready.then(() => true)), new Promise(r => setTimeout(r, 10000))]);
        const m = await page.evaluate(() => ({
          scrollWidth: document.documentElement.scrollWidth,
          innerWidth: window.innerWidth,
          height: document.documentElement.scrollHeight,
          fonts: [...document.fonts].filter(f => f.status === 'loaded').map(f => f.family.replace(/["']/g, '')),
        }));
        m.fonts.forEach(f => fontsLoaded.add(f));
        if (shot.scroll) {
          await page.evaluate(() => {
            const lead = document.querySelector('main .summary') || document.querySelector('main header');
            scrollTo(0, (lead ? lead.getBoundingClientRect().bottom + scrollY : innerHeight) + 200);
          });
          await page.waitForTimeout(400);
        }
        const file = path.join(job.out, `${shot.name}-${scheme}.png`);
        const opts = { path: file, fullPage: shot.full };
        if (shot.full && m.height > MAX_HEIGHT) opts.clip = { x: 0, y: 0, width: shot.width, height: MAX_HEIGHT };
        await page.screenshot(opts);
        shots.push({ file, shot: shot.name, scheme, width: shot.width, pageHeight: m.height,
                     overflowX: m.scrollWidth > m.innerWidth, clipped: Boolean(opts.clip) });
        await ctx.close();
      }
    }
    report.cases.push({ case: job.case, shots, fontsLoaded: [...fontsLoaded], fontErrors: [...fontErrors] });
  }
  await browser.close();
  process.stdout.write(JSON.stringify(report));
})().catch(e => { console.error(e.stack || String(e)); process.exit(1); });
"""


def extract_html(text):
    cut = text.find("\n---\n", max(text.rfind("</main>"), 0))
    if cut != -1:
        text = text[:cut]
    text = re.sub(r"^\s*```(?:html)?[^\n]*\n", "", text)
    return re.sub(r"\n```\s*$", "", text.rstrip())


def html_outputs(outputs_dir):
    for name in sorted(os.listdir(outputs_dir)):
        if not name.endswith(".md"):
            continue
        text = open(os.path.join(outputs_dir, name), encoding="utf-8").read()
        if "<main" in text or "<title>" in text:
            yield name[:-3], extract_html(text)


def find_playwright_core():
    if os.environ.get("PLAYWRIGHT_CORE"):
        return os.environ["PLAYWRIGHT_CORE"]
    found = glob.glob(os.path.expanduser("~/.npm/_npx/*/node_modules/playwright-core"))
    if not found:
        sys.exit("Install playwright-core or set PLAYWRIGHT_CORE to its path")
    return max(found, key=os.path.getmtime)


def capture(out_dir, pages):
    jobs = []
    for case, html in pages:
        case_dir = os.path.join(out_dir, case)
        os.makedirs(case_dir, exist_ok=True)
        page = os.path.join(case_dir, "page.html")
        with open(page, "w", encoding="utf-8") as f:
            f.write(SKELETON_HEAD + html + SKELETON_TAIL)
        jobs.append({"case": case, "url": pathlib.Path(page).as_uri(), "out": case_dir})
    env = dict(os.environ, PLAYWRIGHT_CORE=find_playwright_core())
    proc = subprocess.run(["node", "-e", CAPTURE_JS, json.dumps(jobs)], env=env,
                          capture_output=True, text=True, timeout=600)
    if proc.returncode != 0:
        hint = ("\nChrome could not create the profile lock socket. "
                "Screenshot capture requires Unix socket support."
                if "ProcessSingleton" in proc.stderr else "")
        sys.exit(f"Screenshot capture failed (Node exit {proc.returncode}):\n{proc.stderr[-2000:]}{hint}")
    report = json.loads(proc.stdout)
    with open(os.path.join(out_dir, "capture.json"), "w", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
    return report


def font_note(report, pages):
    wanted = [c for c, html in pages if "fonts.googleapis.com" in html]
    # フォント名では判定しない（ヒラギノのような端末にあるフォントが優先されると、Google Fonts は読まれない）。
    # Google Fonts への通信が失敗したときだけ注記する
    failed = [c for c in report["cases"] if c["case"] in wanted and c["fontErrors"]]
    if not failed:
        return ""
    reason = next((e for c in failed for e in c["fontErrors"]), "Font failed to load")
    return ("> 注: この撮影環境では Google Fonts を読み込めなかった（" + reason + "）。"
            "Web フォントの代わりに、フォント指定の次の候補で表示した画面をレビューしている。"
            "書体そのものの見た目は評価の対象外。\n\n")


def review(out_dir, report, note, round_dir):
    shots = [s["file"] for c in report["cases"] for s in c["shots"]]
    # 生成時点のテンプレートのコピーがあればそれを渡す（作業ツリーが更新されていても、生成時のバージョンで採点する）
    snap = os.path.join(round_dir, "skill", "assets", "doc-page.html")
    template = snap if os.path.exists(snap) else TEMPLATE
    prompt = open(os.path.join(HERE, "visual-review-prompt.md"), encoding="utf-8").read().format(
        env_note=note.strip() or "撮影環境の注記: Google Fonts は読み込めた。",
        shots_dir=out_dir, capture=os.path.join(out_dir, "capture.json"),
        cases=CASES, template=template, shot_list="\n".join(f"- {s}" for s in shots))
    codex_tmp = os.path.join(out_dir, "reviews", ".codex.tmp.md")
    jobs = {
        "claude": (["claude", "-p", prompt, "--model", "opus", "--allowedTools", "Read Glob Grep",
                    "--add-dir", out_dir, "--add-dir", CASES, "--add-dir", os.path.dirname(template)],
                   "stdout"),
        "codex": (["codex", "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only",
                   "-c", "model_reasoning_effort=\"high\"", "-C", out_dir, "-o", codex_tmp,
                   prompt, "-i", *shots], codex_tmp),
    }
    return run_reviewers(jobs, out_dir, os.path.join(out_dir, "reviews"), 2400, header=note)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("round")
    parser.add_argument("--results", default=os.environ.get("WRITE_DOC_RESULTS", DEFAULT_RESULTS))
    parser.add_argument("--out")
    parser.add_argument("--capture-only", action="store_true")
    args = parser.parse_args()
    round_dir = os.path.join(args.results, args.round)
    out_dir = os.path.abspath(args.out or os.path.join(round_dir, "visual"))
    pages = list(html_outputs(os.path.join(round_dir, "outputs")))
    if not pages:
        sys.exit(f"No HTML output in {os.path.join(round_dir, 'outputs')}")
    os.makedirs(out_dir, exist_ok=True)
    report = capture(out_dir, pages)
    note = font_note(report, pages)
    for c in report["cases"]:
        flags = [f"{s['shot']}-{s['scheme']}: horizontal overflow" for s in c["shots"] if s["overflowX"]]
        print(f"{c['case']}: {len(c['shots'])} 枚 {' '.join(flags)}", flush=True)
    if note:
        print(note.strip(), flush=True)
    if args.capture_only:
        return 0
    return 0 if review(out_dir, report, note, round_dir) else 1


if __name__ == "__main__":
    sys.exit(main())
