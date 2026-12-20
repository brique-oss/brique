import json
from pathlib import Path
import tempfile
import unittest

from wrapper.files import write_json_atomic


class AtomicFiles(unittest.TestCase):
    def test_replace_json_and_keep_last_version_on_serialization_failure(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            path = directory / "matter.json"
            write_json_atomic(path, {"value": 1})
            write_json_atomic(path, {"value": "été"})

            with self.assertRaises(TypeError):
                write_json_atomic(path, {"value": object()})

            self.assertEqual(json.loads(path.read_text(encoding="utf-8")), {"value": "été"})
            self.assertEqual(list(directory.iterdir()), [path])
