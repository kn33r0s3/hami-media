import importlib.util
import unittest
from pathlib import Path
from datetime import datetime, timezone


path = Path(__file__).resolve().parent / "evidence-validator.py"
spec = importlib.util.spec_from_file_location("evidence_validator", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def valid_doc():
    return {
        "targetUrl": "http://127.0.0.1:18180",
        "roomId": "room-1",
        "networkKind": "lan",
        "mediaKind": "fake",
        "hostReady": True,
        "viewerReady": True,
        "decodedFrames": 390,
        "timedFPS": 29.996,
        "p99FrameIntervalMs": 50.1,
        "hostChatReceived": True,
        "viewerChatReceived": True,
        "capturedAt": datetime.now(timezone.utc).isoformat()
    }


class EvidenceValidatorTest(unittest.TestCase):
    def test_valid_demo_passes(self):
        self.assertTrue(module.validate_demo(valid_doc())["pass"])

    def test_mutations_fail(self):
        mutations = [
            ("targetUrl", "chrome://intro/welcome"),
            ("networkKind", "unknown"),
            ("mediaKind", "real" if False else "unknown"),
            ("hostReady", False),
            ("decodedFrames", 1),
            ("timedFPS", 20),
            ("hostChatReceived", False)
        ]
        for field, value in mutations:
            doc = valid_doc()
            doc[field] = value
            self.assertFalse(module.validate_demo(doc)["pass"], field)


if __name__ == "__main__":
    unittest.main()
