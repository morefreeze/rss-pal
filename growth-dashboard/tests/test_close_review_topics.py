import json
import os
import tempfile
import time
import unittest
from pathlib import Path
from unittest.mock import patch

import close_review_topics as crt


VERSION = "a" * 64
OTHER_VERSION = "b" * 64


class CloseGuardTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        (self.root / "feishu-dialogue-jobs/pending").mkdir(parents=True)
        (self.root / "feishu-dialogue-jobs/processing").mkdir(parents=True)
        (self.root / "feishu-dialogue-outbox/pending").mkdir(parents=True)

    def _write_state(self, topics):
        (self.root / "feishu-review-state.json").write_text(
            json.dumps({"topics": topics}), encoding="utf-8")

    def _write_job(self, rel, data, mtime=None):
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(data), encoding="utf-8")
        if mtime is not None:
            os.utime(path, (mtime, mtime))
        return path

    def _topics(self):
        return {
            "busy": {"resolved": "approved", "message": "om_busy", "version": VERSION},
            "idle": {"resolved": "rejected", "message": "om_idle", "version": OTHER_VERSION},
        }

    def _run_main(self):
        closed = []
        with patch.object(crt, "ROOT", self.root), \
                patch.object(crt, "close", side_effect=lambda v, s: closed.append((v, s))):
            crt.main()
        return closed

    def test_active_job_by_item_id_skips_only_that_topic(self):
        self._write_state(self._topics())
        self._write_job(Path("feishu-dialogue-jobs/pending/j.json"),
                        {"item_id": "busy", "root_id": "om_busy"})
        closed = self._run_main()
        self.assertEqual(closed, [(OTHER_VERSION, "rejected")])

    def test_active_job_by_root_id_skips_topic(self):
        self._write_state(self._topics())
        self._write_job(Path("feishu-dialogue-outbox/pending/o.json"),
                        {"item_id": "something-else", "root_id": "om_idle"})
        closed = self._run_main()
        self.assertEqual(closed, [(VERSION, "approved")])

    def test_processing_job_also_blocks(self):
        self._write_state(self._topics())
        self._write_job(Path("feishu-dialogue-jobs/processing/p.json"),
                        {"item_id": "busy", "root_id": "om_busy"})
        closed = self._run_main()
        self.assertEqual([v for v, _ in closed], [OTHER_VERSION])

    def test_stale_job_beyond_age_does_not_block(self):
        self._write_state(self._topics())
        old = time.time() - crt.DIALOGUE_JOB_MAX_AGE_SECONDS - 10
        self._write_job(Path("feishu-dialogue-jobs/pending/old.json"),
                        {"item_id": "busy", "root_id": "om_busy"}, mtime=old)
        closed = self._run_main()
        self.assertEqual(len(closed), 2)

    def test_helper_refs_and_predicate(self):
        self._write_job(Path("feishu-dialogue-jobs/pending/j.json"),
                        {"item_id": "i1", "root_id": "om_r1"})
        item_ids, root_ids = crt.active_dialogue_refs(self.root)
        self.assertEqual(item_ids, {"i1"})
        self.assertEqual(root_ids, {"om_r1"})
        refs = (item_ids, root_ids)
        self.assertTrue(crt.topic_has_active_dialogue("i1", {"message": "om_x"}, refs))
        self.assertTrue(crt.topic_has_active_dialogue("i2", {"message": "om_r1"}, refs))
        self.assertFalse(crt.topic_has_active_dialogue("i2", {"message": "om_x"}, refs))

    def test_no_state_file_is_noop(self):
        with patch.object(crt, "ROOT", self.root), patch.object(crt, "close") as close_mock:
            crt.main()
        close_mock.assert_not_called()


if __name__ == "__main__":
    unittest.main()
