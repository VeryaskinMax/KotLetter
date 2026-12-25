#!/bin/sh
# Run on a Mac with the Android IMAP fixture in the same checkout.
# --timer keeps the list watcher off and waits for normal polling (5 minutes).
# --background repeats the same changes under a covering window and in the Dock.
set -eu
cd "$(dirname "$0")/.."
if [ -z "${KOTLETTER_WORK:-}" ]; then
  exec Packaging/with-build-work.sh sh Tests/live-bench.sh "$@"
fi
base=$PWD
out=$KOTLETTER_WORK
case "$out" in "$base"/.build/work.noindex/job.*) ;; *) exit 1 ;; esac
cases=list
case "${1:-}" in
  --timer) set -- ;;
  --background) cases="covered minimized"; set -- -D FAST ;;
  '') set -- -D FAST ;;
  *) echo 'Usage: Tests/live-bench.sh [--timer|--background]' >&2; exit 1 ;;
esac
test ! -e "$out/Transport" && test ! -e "$out/Sources" || exit 1
cp -R Transport Sources Tests/LiveBench.swift "$out/"
cp ../android/tests/imap_fixture.go "$out/fixture.go"
# The memory fixture stores the folder list per connection. Simulate
# creation of one mailbox across sessions, including existing ones.
cat >> "$out/fixture.go" <<'GO'

func (u observer) CreateMailbox(name string) error {
	if name != "NewFolder" || u.reader == nil {
		return backend.ErrNoSuchMailbox
	}
	return os.WriteFile(filepath.Join(filepath.Dir(u.reader.next), "newfolder"), nil, 0600)
}

func (u observer) ListMailboxes(subscribed bool) ([]backend.Mailbox, error) {
	if u.reader != nil {
		if _, err := os.Stat(filepath.Join(filepath.Dir(u.reader.next), "newfolder")); err == nil {
			if _, err := u.User.GetMailbox("NewFolder"); err != nil {
				if err := u.User.CreateMailbox("NewFolder"); err != nil {
					return nil, err
				}
			}
		}
	}
	return u.User.ListMailboxes(subscribed)
}
GO
# Trust the throwaway CA only in this disposable worker.
cat > "$out/Transport/fixture_ca.go" <<'GO'
package main

import (
	"crypto/x509"
	"os"
)

func init() {
	raw, err := os.ReadFile(os.Getenv("BENCH_CA"))
	pool := x509.NewCertPool()
	if err != nil || !pool.AppendCertsFromPEM(raw) {
		panic("fixture CA")
	}
	x509.SetFallbackRoots(pool)
}
GO
cd "$out/Transport"
go build -buildvcs=false -mod=readonly -o "$out/imap" "$out/fixture.go"
go build -buildvcs=false -mod=readonly -o "$out/kotletter-mail" .
cd "$out"
swiftc -j 3 -D UI_TEST_HOST "$@" -parse-as-library -swift-version 5 -target "$(uname -m)-apple-macos14.0" \
  -module-cache-path "$out/swift-cache" Sources/KotLetter/*.swift LiveBench.swift -o "$out/LiveBench"

run_case() (
export WINDOW_TEST="$1" KOTLETTER_WORK="$out/$1"
mkdir "$KOTLETTER_WORK"
cd "$KOTLETTER_WORK"
echo "$WINDOW_TEST"
export BENCH_CA="$PWD/ca.pem"
"$out/imap" -port 0 -ca "$BENCH_CA" -moves -idle >server.log 2>&1 &
server=$!
trap 'kill "$server" 2>/dev/null || :' EXIT
while ! grep -q '^READY ' server.log; do kill -0 "$server" || exit 1; sleep .1; done
port=$(sed -n 's/^READY 127.0.0.1://p' server.log)
python3 -u - "$port" <<'PY'
import imaplib
import os
import ssl
import subprocess
import sys
import time

port = sys.argv[1]
environment = dict(os.environ, GODEBUG="x509usefallbackroots=1")
with subprocess.Popen(["../LiveBench", port], env=environment, stdout=subprocess.PIPE, text=True) as model:
    try:
        deadline = time.monotonic() + 25
        while not os.path.exists("ready"):
            if model.poll() is not None or time.monotonic() > deadline:
                raise RuntimeError("UI model did not start")
            time.sleep(.02)
        tls = ssl.create_default_context(cafile=os.environ["BENCH_CA"])
        start = {}
        with imaplib.IMAP4_SSL("127.0.0.1", int(port), ssl_context=tls, timeout=8) as server:
            server.login("reader@example.test", "Fixture123")
            if server.select("Archive") != ("OK", [b"3"]):
                raise RuntimeError("expected three messages")
            if server.uid("STORE", "41", "+FLAGS.SILENT", r"(\Seen \Flagged)")[0] != "OK":
                raise RuntimeError("STORE failed")
            start["flags"] = time.time()
            time.sleep(9)
            if server.uid("MOVE", "42", "Trash")[0] != "OK":
                raise RuntimeError("MOVE failed")
            start["move"] = time.time()
            time.sleep(9)
            if server.create("NewFolder")[0] != "OK":
                raise RuntimeError("CREATE failed")
            start["list"] = time.time()
        stdout, _ = model.communicate(timeout=350)
        if model.returncode:
            raise RuntimeError(f"model exited with code {model.returncode}")
        for result in stdout.splitlines():
            name, stamp = result.split()
            elapsed = float(stamp) - start.pop(name)
            print(f"{name}: {elapsed:.3f} s")
        if start:
            raise RuntimeError(f"missing results: {list(start)}")
    finally:
        if model.poll() is None:
            model.terminate()
PY
)
for mode in $cases; do run_case "$mode"; done
