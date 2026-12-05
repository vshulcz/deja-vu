import json
from datetime import datetime
from pathlib import Path
import tempfile
import unittest

from mcp_shared_bench import corpus


class SyntheticCorpusTests(unittest.TestCase):
    def test_valid_timestamps_and_path_independent_fingerprint(self):
        with tempfile.TemporaryDirectory() as first, tempfile.TemporaryDirectory() as second:
            first_root, second_root = Path(first), Path(second)
            self.assertEqual(corpus(first_root, 6, 64), corpus(second_root, 6, 64))
            files = list((first_root / "claude").glob("*/*.jsonl"))
            self.assertEqual(len(files), 6)
            message_counts = set()
            text_lengths = set()
            for path in files:
                messages = [json.loads(line) for line in path.read_text().splitlines()]
                message_counts.add(len(messages))
                for message in messages:
                    self.assertIsNotNone(datetime.fromisoformat(message["timestamp"]).tzinfo)
                    self.assertTrue(message["sessionId"].startswith("synthetic-"))
                    self.assertTrue(Path(message["cwd"]).is_relative_to(first_root))
                    text_lengths.add(len(message["message"]["content"]))
            self.assertGreater(len(message_counts), 1)
            self.assertGreater(len(text_lengths), 1)


if __name__ == "__main__":
    unittest.main()
