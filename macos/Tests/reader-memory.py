"""Compare peak RSS of KotLetter's local mail worker on macOS, using a temporary profile."""

import json
import re
import statistics
import subprocess
import sys
import tempfile
from pathlib import Path


def run(executable, root, **operation):
    request = dict(profile="reader", root=root, attachments=root + "/attachments", **operation)
    process = subprocess.run(
        ["/usr/bin/time", "-l", str(executable)],
        input=json.dumps(request).encode() + b"\n",
        capture_output=True,
        check=True,
    )
    response = json.loads(process.stdout.splitlines()[0])
    if "error" in response:
        raise RuntimeError(response["error"])
    peak = re.search(rb"(\d+)\s+maximum resident set size", process.stderr)
    if not peak:
        raise RuntimeError(process.stderr.decode(errors="replace"))
    return response["result"], int(peak[1])


def compare(worker, root, name, full, compact):
    peaks = [[], []]
    for iteration in range(6):
        results = {}
        # Alternate order after one warm-up pair to reduce cache bias.
        for index in ((0, 1) if iteration % 2 == 0 else (1, 0)):
            result, peak = run(worker, root, **(full, compact)[index])
            assert len(result) == 120
            results[index] = result
            if iteration:
                peaks[index].append(peak)
        for before, after in zip(results[0], results[1]):
            assert before["ID"] == after["ID"]
            if name == "forward":
                assert before["HTML"] and not after["HTML"]
                before["HTML"] = ""
                assert before == after
            elif before["ID"] == full["id"]:
                assert before == after
            else:
                assert after["BodyDeferred"] and before["Body"].startswith(after["Body"])
                assert before["Subject"] == after["Subject"]
    medians = [statistics.median(sample) / (1024 ** 2) for sample in peaks]
    print(f"{name} median peak RSS (MiB): full={medians[0]:.2f}, compact={medians[1]:.2f}")


def measure(worker, root):
    fixture = Path(__file__).resolve().parents[1] / ".build/products.noindex/KotLetterUITests.app/Contents/MacOS/kotletter-mail"
    ready, _ = run(fixture, root, action="readerFixture")
    assert ready
    ids = []
    for folder in ("Отправленные", "Входящие"):
        ids.extend(run(worker, root, action="folderIDs", folder=folder)[0])
    assert len(set(ids)) == 120
    sent, _ = run(worker, root, action="list", folder="Отправленные", size=100, page=1)
    opened = dict(action="open", id=sent["items"][0]["ID"])
    compare(worker, root, "open", opened, dict(opened, compactThread=True))
    compare(worker, root, "forward", dict(action="selectedLetters", ids=ids), dict(action="forwardLetters", ids=ids))


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.platform != "darwin":
        sys.exit("Usage on macOS: python3 Tests/reader-memory.py path/to/kotletter-mail")
    with tempfile.TemporaryDirectory() as directory:
        measure(Path(sys.argv[1]).resolve(), directory)
