#!/bin/sh
# Explicit one-time enrollment. Ordinary builds never access the private Sparkle key.
set -eu
cd "$(dirname "$0")/.."
. Packaging/identity.sh
[ "$identity" != - ] || { echo "Configure the local signing certificate first." >&2; exit 1; }
public="$config/sparkle.pub"
[ ! -e "$public" ] && [ ! -L "$public" ] || { echo "Sparkle is already configured." >&2; exit 1; }
umask 077
. Packaging/build-work.sh
start_build
. Packaging/sparkle.sh
sparkle_tools
"$work/bin/generate_keys" --account "$sparkle_account"
"$work/bin/generate_keys" --account "$sparkle_account" -p > "$work/sparkle.pub"
python3 - "$work/sparkle.pub" <<'PY'
import base64, pathlib, sys
if len(base64.b64decode(pathlib.Path(sys.argv[1]).read_text().strip(), validate=True)) != 32:
    sys.exit("Invalid Sparkle public key")
PY
cp -n "$work/sparkle.pub" "$public"
cmp "$work/sparkle.pub" "$public"
