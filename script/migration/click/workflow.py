import json
from pathlib import Path

from app import transcript


def test_export_transcript():
    Path("/tmp/observations.json").write_text(json.dumps({"transcript": transcript()}))
