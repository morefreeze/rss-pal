#!/usr/bin/env python3
"""Context budget gate: token heuristic, limits, and report exit codes.

Uses only the standard library, matching the rest of `scripts/tests`.
"""
import importlib.util
import pathlib
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts" / "check-context-budget.py"

spec = importlib.util.spec_from_file_location("check_context_budget", SCRIPT)
budget = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = budget
spec.loader.exec_module(budget)


class TokenHeuristicTest(unittest.TestCase):
    def test_cjk_costs_one_token_per_character(self):
        self.assertAlmostEqual(budget.estimate_tokens("中文上下文"), 5.0, places=6)

    def test_ascii_costs_0_28_token_per_character(self):
        self.assertAlmostEqual(budget.estimate_tokens("abcdefghij"), 2.8, places=6)

    def test_mixed_text_sums_both_weights(self):
        # 2 CJK + 10 ASCII
        self.assertAlmostEqual(budget.estimate_tokens("中文abcdefghij"), 2 + 2.8, places=6)

    def test_rounded_tokens_is_deterministic(self):
        text = "RSS Pal 上下文预算"
        self.assertEqual(budget.rounded_tokens(text), round(budget.estimate_tokens(text)))


class FrontmatterTest(unittest.TestCase):
    def test_split_frontmatter_returns_meta_and_body(self):
        meta, body = budget.split_frontmatter("---\nname: x\n---\n\n# Body\n")
        self.assertEqual(meta.strip(), "name: x")
        self.assertEqual(body.strip(), "# Body")

    def test_split_frontmatter_without_meta_keeps_body(self):
        meta, body = budget.split_frontmatter("# Body\n")
        self.assertEqual(meta, "")
        self.assertEqual(body, "# Body\n")


class ReportTest(unittest.TestCase):
    def _finding(self, tokens, limit=10):
        return budget.Finding(path="x.md", tokens=tokens, limit=limit, kind="agent-file")

    def test_report_fails_when_over_limit(self):
        self.assertEqual(budget.report([self._finding(11)], target=10, strict_target=False), 1)

    def test_report_passes_at_limit(self):
        self.assertEqual(budget.report([self._finding(10)], target=10, strict_target=False), 0)

    def test_target_is_a_warning_not_a_failure(self):
        finding = self._finding(9, limit=10)
        self.assertEqual(budget.report([finding], target=5, strict_target=True), 0)

    def test_target_warning_is_off_by_default(self):
        finding = self._finding(9, limit=10)
        self.assertEqual(budget.report([finding], target=5, strict_target=False), 0)


class RepoFixtureTest(unittest.TestCase):
    """End-to-end runs against temporary repositories."""

    def _write(self, root, rel, text):
        path = pathlib.Path(root, rel)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def test_collects_agent_files_and_skills(self):
        with tempfile.TemporaryDirectory() as root:
            self._write(root, "CLAUDE.md", "# rules")
            self._write(root, "AGENTS.md", "# index")
            self._write(
                root,
                ".agents/skills/demo/SKILL.md",
                "---\nname: demo\ndescription: short\n---\n\nbody\n",
            )
            findings = budget.collect(root)
        kinds = {item.kind for item in findings}
        self.assertEqual(kinds, {"agent-file", "skill-body", "skill-description"})

    def test_missing_agent_files_is_a_usage_error(self):
        with tempfile.TemporaryDirectory() as root:
            self.assertEqual(budget.main(["--repo", root]), 2)

    def test_over_budget_skill_body_exits_nonzero(self):
        with tempfile.TemporaryDirectory() as root:
            self._write(root, "CLAUDE.md", "ok")
            body = "x" * (int(budget.SKILL_FILE_LIMIT / budget.TOKENS_PER_OTHER * 1.1))
            self._write(root, ".agents/skills/big/SKILL.md", f"---\ndescription: d\n---\n{body}")
            self.assertEqual(budget.main(["--repo", root]), 1)

    def test_repository_context_is_within_budget(self):
        self.assertEqual(budget.main(["--repo", str(ROOT)]), 0)


if __name__ == "__main__":
    unittest.main()
