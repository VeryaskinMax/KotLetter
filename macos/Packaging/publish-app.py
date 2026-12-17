"""Publish a verified macOS build. Keep the previous app intact on build failure."""
import ctypes
import os
from pathlib import Path
import plistlib
import sys

BUNDLES = {"KotLetter.app": "ru.kotletter.desktop", "KotLetterUITests.app": "ru.kotletter.ui-tests"}


def check_app(path):
    if path.is_symlink() or not path.is_dir():
        raise SystemExit(f"Unexpected build output: {path}")
    with (path / "Contents/Info.plist").open("rb") as stream:
        info = plistlib.load(stream)
    if (info.get("CFBundleIdentifier") != BUNDLES[path.name]
            or info.get("CFBundleExecutable") != path.stem):
        raise SystemExit(f"Unexpected app identity: {path}")


def publish(app):
    root = Path.cwd() / ".build"
    products = root / "products.noindex"
    if (app.name not in BUNDLES or app.parent.parent != root / "work.noindex"
            or not app.parent.name.startswith("job.") or app.resolve() != app
            or products.is_symlink()):
        raise SystemExit("Invalid build path")
    check_app(app)
    products.mkdir(exist_ok=True)
    target = products / app.name
    # The old product lands in this job's private directory for the EXIT trap.
    # renamex_np is atomic on macOS, including when two compilers finish together.
    rename = ctypes.CDLL(None, use_errno=True).renamex_np
    rename.argtypes = (ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint)
    swap, exclusive = 0x00000002, 0x00000004
    flags = exclusive
    if os.path.lexists(target):
        check_app(target)
        flags = swap
    if rename(os.fsencode(app), os.fsencode(target), flags):
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err), target)
    print(target)


if __name__ == "__main__":
    publish(Path(sys.argv[1]))
