#!/usr/bin/env python3

import argparse
import json
import sys
from datetime import datetime, timezone


def validate_demo(doc):
    errors = []
    required = (
        "targetUrl", "roomId", "networkKind", "mediaKind",
        "hostReady", "viewerReady", "decodedFrames",
        "timedFPS", "p99FrameIntervalMs",
        "hostChatReceived", "viewerChatReceived",
        "capturedAt"
    )
    for field in required:
        if field not in doc:
            errors.append("missing:" + field)

    if doc.get("targetUrl") not in (None, "") and not str(doc["targetUrl"]).startswith("http"):
        errors.append("targetUrl:not-http")
    if doc.get("networkKind") not in ("loopback", "lan", "wan"):
        errors.append("networkKind:invalid")
    if doc.get("mediaKind") not in ("fake", "real"):
        errors.append("mediaKind:invalid")
    if doc.get("hostReady") is not True:
        errors.append("hostReady:false")
    if doc.get("viewerReady") is not True:
        errors.append("viewerReady:false")
    if not isinstance(doc.get("decodedFrames"), (int, float)) or doc["decodedFrames"] < 24:
        errors.append("decodedFrames:<24")
    if not isinstance(doc.get("timedFPS"), (int, float)) or doc["timedFPS"] < 29:
        errors.append("timedFPS:<29")
    if not isinstance(doc.get("p99FrameIntervalMs"), (int, float)) or doc["p99FrameIntervalMs"] > 150:
        errors.append("p99FrameIntervalMs:>150")
    if doc.get("hostChatReceived") is not True:
        errors.append("hostChatReceived:false")
    if doc.get("viewerChatReceived") is not True:
        errors.append("viewerChatReceived:false")
    if not doc.get("capturedAt"):
        errors.append("capturedAt:missing")
    else:
        try:
            captured = datetime.fromisoformat(str(doc["capturedAt"]).replace("Z", "+00:00"))
            age = datetime.now(timezone.utc) - captured.astimezone(timezone.utc)
            if age.total_seconds() > 120:
                errors.append("capturedAt:stale")
        except ValueError:
            errors.append("capturedAt:invalid")
    return {"pass": len(errors) == 0, "errors": errors}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("json_file")
    args = parser.parse_args()
    with open(args.json_file, "r", encoding="utf-8") as stream:
        doc = json.load(stream)
    result = validate_demo(doc)
    print(json.dumps(result, sort_keys=True))
    return 0 if result["pass"] else 1


if __name__ == "__main__":
    sys.exit(main())
