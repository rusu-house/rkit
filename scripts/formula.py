"""Verify a complete native release before emitting the Homebrew formula."""
import hashlib
import json
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[1]


def formula(assets, repo, tag):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*", repo):
        raise ValueError("expected owner/repo")
    version = json.loads((ROOT / ".claude-plugin/plugin.json").read_text())["version"]
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag) or tag != f"v{version}":
        raise ValueError("tag and plugin version must match")
    home = f"https://github.com/{repo}"
    lines = [
        "class Rkit < Formula",
        '  desc "Rusu Kit harness for coding agents"',
        f'  homepage "{home}"',
        f'  version "{version}"',
        '  license all_of: ["MIT", "Apache-2.0"]',
    ]
    for system in ("macos", "linux"):
        lines.append(f"  on_{system} do")
        for cpu, block in (("aarch64", "arm"), ("x86_64", "intel")):
            name = f"rkit-{system}-{cpu}"
            binary = (assets / name).read_bytes()
            digest = hashlib.sha256(binary).hexdigest()
            if not binary or (assets / f"{name}.sha256").read_text().strip() != digest:
                raise ValueError(f"invalid SHA-256 for {name}")
            lines.extend([
                f"    on_{block} do",
                f'      url "{home}/releases/download/{tag}/{name}", using: :nounzip',
                f'      sha256 "{digest}"',
                "    end",
            ])
        lines.append("  end")
    return "\n".join(lines) + """
  def install
    bin.install Dir["rkit-*"].fetch(0) => "rkit"
    chmod 0755, bin/"rkit"
  end

  def caveats
    "Run rkit setup after installing or upgrading to refresh your agent integrations."
  end

  test do
    assert_equal "rkit #{version}", shell_output("#{bin}/rkit --version").strip
  end
end"""


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("usage: formula.py ASSET_DIR OWNER/REPO vX.Y.Z")
    try:
        print(formula(Path(sys.argv[1]), sys.argv[2], sys.argv[3]))
    except (OSError, ValueError) as error:
        sys.exit(str(error))
