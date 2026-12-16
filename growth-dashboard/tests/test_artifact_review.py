import unittest

from artifact_review import with_review


class ArtifactReviewTests(unittest.TestCase):
    def test_dashboard_preserves_snapshot_and_active_editor(self):
        html = """<body><a>页内预览</a><script>
        function showArticle(qid, preserveScroll) {
          document.getElementById("rv-back-btn").addEventListener("click", back);
        }
        if (currentArticleId) { showArticle(currentArticleId, true); }
        </script></body>"""
        output = with_review(html)
        self.assertIn("页内审批", output)
        self.assertIn("currentArticleId && !detachReview", output)
        self.assertIn("attachReview(qid,", output)
        self.assertEqual(output, with_review(output))
        with self.assertRaises(ValueError):
            with_review("<body></body>")

    def test_article_uses_local_frame_without_remote_decision_handler(self):
        output = with_review("<body>原文</body>", "draft_1")
        self.assertIn('attachReview("draft_1")', output)
        self.assertIn("event.source !== frame.contentWindow", output)
        self.assertIn("只读快照", output)
        self.assertIn("http://127.0.0.1:9987", output)
        self.assertNotIn("fetch(", output)
        self.assertNotIn("approved", output)
        self.assertEqual(output, with_review(output, "draft_1"))
        with self.assertRaises(ValueError):
            with_review("<body></body>", "../wrong")
