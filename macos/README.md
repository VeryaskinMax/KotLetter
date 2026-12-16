# Building KotLetter on macOS

Use macOS 14 or later, Apple Command Line Tools with Swift and the macOS SDK, Go 1.26.1 and Python 3.10 or newer. Keep CGO enabled for SQLite. The packaging script targets Apple Silicon. Run commands in this directory.

```sh
python3 Tests/check-localization.py
./Tests/release.sh
./build.sh
sh Packaging/sign-app.sh verify .build/KotLetter.app
```

The release tests use fixtures and loopback servers. The first run may need network access for Go modules. Additional interactive UI tests require a logged-in desktop. Never test with a real profile or run a second copy against an open store. Use a separate macOS account for manual experiments.

## Signing

A fresh machine builds with an ad hoc signature and direct Keychain access. No developer certificate or saved mail credentials are included in the source distribution.

For local development with a persistent signing identity, read [identity.sh](Packaging/identity.sh) and [vault.sh](Packaging/vault.sh). Use your own Keychain code-signing certificate. A configured Mac reads the 40-character public fingerprint from `~/Library/Application Support/KotLetter/Signing/identity.sha1`. Run `sh Packaging/vault.sh prepare` once for a new identity. Further builds verify and reuse the signed service. Keep the private key and the signing directory outside the source tree.

If your own OAuth registrations require client IDs, set `KOTLETTER_GOOGLE_CLIENT_ID` or `KOTLETTER_MICROSOFT_CLIENT_ID` at build time. Those values are visible in the resulting app. Never supply a client secret through them.

## Disk image

```sh
./package-dmg.sh .build/KotLetter.app .build/KotLetter-1.1.0-arm64.dmg
```

The script creates a temporary volume and uses Finder to arrange its contents. It requires a logged-in desktop and Finder automation permission. Local signatures do not provide Apple Developer ID distribution or notarization. For distribution outside your own Mac, plan signing and notarization separately.
