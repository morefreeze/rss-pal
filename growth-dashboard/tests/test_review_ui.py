"""Static checks for the /review KPI band plus a JSDOM render test when available.

The JSDOM part needs a `node_modules` containing jsdom. Point
`REVIEW_UI_DEPS` at one (or place it in `growth-dashboard/node_modules`) and the
test executes `review_ui.cjs`; otherwise it skips with an explicit message.
"""

import os
import shutil
import subprocess
import unittest
from pathlib import Path

STATIC = Path(__file__).resolve().parents[1] / "static"


class ReviewUiStaticTest(unittest.TestCase):
    def test_page_has_native_svg_and_no_legacy_board(self):
        html = (STATIC / "review.html").read_text(encoding="utf-8")
        js = (STATIC / "review.js").read_text(encoding="utf-8")
        css = (STATIC / "review.css").read_text(encoding="utf-8")
        self.assertIn('id="review-insight"', html)
        self.assertIn('id="review-kpi"', html)
        self.assertIn('id="review-chart"', html)
        self.assertNotIn("审批看板", html)
        # native SVG, zero third-party charting/CDN dependency
        for token in ("viewBox", "chart-line", "chart-today-line", "chart-hit", "chart-tooltip"):
            self.assertIn(token, js)
        for token in (".chart-line.is-published", ".chart-line.is-approve", ".chart-line.is-pending",
                      ".chart-tooltip", ".kpi-row"):
            self.assertIn(token, css)
        for marker in ("cdn", "fonts.googleapis", "d3.min.js", "chart.js"):
            self.assertNotIn(marker, (html + js + css).lower())

    def test_post_target_fields_render_outside_comments(self):
        js = (STATIC / "review.js").read_text(encoding="utf-8")
        self.assertIn("发布目标", js)
        self.assertIn("isComment(it)", js)
        self.assertIn("targetBlock(it)", js)


class ReviewUiRenderTest(unittest.TestCase):
    def deps(self):
        explicit = os.environ.get("REVIEW_UI_DEPS")
        if explicit:
            return explicit
        local = Path(__file__).resolve().parents[1] / "node_modules"
        return str(local) if (local / "jsdom").is_dir() else None

    def test_jsdom_render(self):
        deps = self.deps()
        if not deps:
            self.skipTest("jsdom unavailable; set REVIEW_UI_DEPS to a node_modules containing jsdom")
        if shutil.which("node") is None:
            self.skipTest("node is not installed")
        script = Path(__file__).with_name("review_ui.cjs")
        res = subprocess.run(
            ["node", str(script)],
            env={**os.environ, "NODE_PATH": deps},
            capture_output=True,
            text=True,
            timeout=40,
        )
        self.assertEqual(res.returncode, 0, res.stderr or res.stdout)
        self.assertIn("review ui ok", res.stdout)


if __name__ == "__main__":
    unittest.main()
