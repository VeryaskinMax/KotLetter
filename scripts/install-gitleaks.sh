#!/bin/sh
# Install only in this checkout. Pin upstream archive hashes for each supported host.
set -eu
umask 077
cd "$(dirname "$0")/.."
version=8.30.1
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) platform=darwin_arm64; sha=b40ab0ae55c505963e365f271a8d3846efbc170aa17f2607f13df610a9aeb6a5 ;;
  Darwin-x86_64) platform=darwin_x64; sha=dfe101a4db2255fc85120ac7f3d25e4342c3c20cf749f2c20a18081af1952709 ;;
  Linux-aarch64|Linux-arm64) platform=linux_arm64; sha=e4a487ee7ccd7d3a7f7ec08657610aa3606637dab924210b3aee62570fb4b080 ;;
  Linux-x86_64) platform=linux_x64; sha=551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb ;;
  *) echo 'Unsupported platform. Install Gitleaks separately.' >&2; exit 1 ;;
esac
mkdir -p .build/tools
tmp=$(mktemp -d .build/tools/scanner.XXXXXXXX)
trap 'rm -f "$tmp/release.tar.gz" "$tmp/gitleaks"; rmdir "$tmp"' EXIT
archive="gitleaks_${version}_${platform}.tar.gz"
curl -fsSL --proto '=https' --proto-redir '=https' --retry 2 --max-time 90 \
  "https://github.com/gitleaks/gitleaks/releases/download/v$version/$archive" -o "$tmp/release.tar.gz"
printf '%s  %s\n' "$sha" "$tmp/release.tar.gz" | shasum -a 256 -c -
tar -xzf "$tmp/release.tar.gz" -O gitleaks > "$tmp/gitleaks"
chmod 700 "$tmp/gitleaks"
"$tmp/gitleaks" version
mv "$tmp/gitleaks" .build/tools/gitleaks
