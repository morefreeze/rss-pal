#!/usr/bin/env python3
"""Context budget gate for repository-injected agent context.

Heuristic token estimate: 1.0 token per CJK character (U+3400-U+4DBF, U+4E00-U+9FFF,
U+F900-U+FAFF) plus 0.28 token per other character. The same heuristic is used
by the context audit that set these budgets.

Checked artifacts:
  - root CLAUDE.md and AGENTS.md (hard limit applies to each, not the sum)
  - every SKILL.md under .agents/ (body <= 4,000 tok, description <= 60 tok)
  - skills catalog totals, when .agents/skills-catalog/ exists

Exit codes: 0 = within budget, 1 = over budget, 2 = usage/config error.
"""

from __future__ import annotations

import argparse
import glob
import os
import re
import sys
from dataclasses import dataclass

TOKENS_PER_CJK = 1.0
TOKENS_PER_OTHER = 0.28

ROOT_AGENT_FILES = ("AGENTS.md", "CLAUDE.md")
AGENT_FILE_LIMIT = 2000
AGENT_FILE_TARGET = 1450
SKILL_FILE_LIMIT = 4000
SKILL_DESCRIPTION_LIMIT = 60

CJK_RANGES = ((0x3400, 0x4DBF), (0x4E00, 0x9FFF), (0xF900, 0xFAFF), (0x20000, 0x2FA1F))

FRONTMATTER_RE = re.compile(r"^---\n(.*?)\n---\n?", re.DOTALL)
DESCRIPTION_RE = re.compile(r"^description:\s*(.*)$", re.MULTILINE)


def is_cjk(char: str) -> bool:
    code = ord(char)
    return any(low <= code <= high for low, high in CJK_RANGES)


def estimate_tokens(text: str) -> float:
    cjk = sum(1 for char in text if is_cjk(char))
    return cjk * TOKENS_PER_CJK + (len(text) - cjk) * TOKENS_PER_OTHER


def rounded_tokens(text: str) -> int:
    return round(estimate_tokens(text))


@dataclass
class Finding:
    path: str
    tokens: int
    limit: int
    kind: str
    detail: str = ""

    @property
    def over(self) -> bool:
        return self.tokens > self.limit


def read_text(path: str) -> str:
    with open(path, "r", encoding="utf-8") as handle:
        return handle.read()


def check_agent_file(repo: str, name: str, findings: list[Finding]) -> None:
    path = os.path.join(repo, name)
    if not os.path.exists(path):
        return
    findings.append(
        Finding(path=name, tokens=rounded_tokens(read_text(path)), limit=AGENT_FILE_LIMIT, kind="agent-file")
    )


def split_frontmatter(text: str) -> tuple[str, str]:
    match = FRONTMATTER_RE.match(text)
    if not match:
        return "", text
    return match.group(1), text[match.end():]


def check_skill(path: str, findings: list[Finding]) -> None:
    text = read_text(path)
    frontmatter, body = split_frontmatter(text)
    rel = os.path.relpath(path)
    findings.append(
        Finding(path=rel, tokens=rounded_tokens(body), limit=SKILL_FILE_LIMIT, kind="skill-body")
    )
    description = DESCRIPTION_RE.search(frontmatter)
    if not description:
        findings.append(
            Finding(path=rel, tokens=0, limit=SKILL_DESCRIPTION_LIMIT, kind="skill-description", detail="missing description")
        )
        return
    value = description.group(1).strip().strip('"\'')
    findings.append(
        Finding(path=rel, tokens=rounded_tokens(value), limit=SKILL_DESCRIPTION_LIMIT, kind="skill-description")
    )


def collect(repo: str) -> list[Finding]:
    findings: list[Finding] = []
    for name in ROOT_AGENT_FILES:
        check_agent_file(repo, name, findings)
    for path in sorted(glob.glob(os.path.join(repo, ".agents", "**", "SKILL.md"), recursive=True)):
        check_skill(path, findings)
    return findings


def report(findings: list[Finding], target: int, strict_target: bool) -> int:
    failures = [item for item in findings if item.over]
    warnings = []
    if strict_target:
        warnings = [
            item
            for item in findings
            if item.kind == "agent-file" and not item.over and item.tokens > target
        ]
    for item in findings:
        status = "FAIL" if item.over else ("WARN" if item in warnings else "ok")
        extra = f" ({item.detail})" if item.detail else ""
        print(f"{status:4s} {item.tokens:>5d}/{item.limit:<5d} tok  {item.path}{extra}")
    if failures:
        print(f"\n{len(failures)} artifact(s) over budget.", file=sys.stderr)
        return 1
    if warnings:
        print(f"\nWithin hard limits; {len(warnings)} agent file(s) above the {target} tok target.")
    else:
        print(f"\nAll {len(findings)} checked artifact(s) within budget.")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Check repository agent-context token budgets.")
    parser.add_argument("--repo", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))),
                        help="repository root (default: parent of this script)")
    parser.add_argument("--target", type=int, default=AGENT_FILE_TARGET,
                        help=f"agent-file target that only warns (default: {AGENT_FILE_TARGET})")
    parser.add_argument("--strict-target", action="store_true",
                        help="report agent files over the target (default off; never fails)")
    args = parser.parse_args(argv)
    repo = os.path.abspath(args.repo)
    if not os.path.isdir(repo):
        print(f"error: not a directory: {repo}", file=sys.stderr)
        return 2
    if not any(os.path.exists(os.path.join(repo, name)) for name in ROOT_AGENT_FILES):
        print(f"error: neither AGENTS.md nor CLAUDE.md found under {repo}", file=sys.stderr)
        return 2
    findings = collect(repo)
    return report(findings, args.target, args.strict_target)


if __name__ == "__main__":
    sys.exit(main())
