# Building KotLetter on macOS

Use macOS 14 or later, Apple Command Line Tools with Swift and the macOS SDK, Go 1.26.12 and Python 3.10 or newer. Keep CGO enabled for SQLite. The packaging script targets Apple Silicon. Run commands in this directory.

```sh
python3 Tests/check-localization.py
./Tests/release.sh
./build.sh
sh Packaging/sign-app.sh verify .build/products.noindex/KotLetter.app
```

The release tests use fixtures and loopback servers. The release check verifies Go modules and runs `govulncheck` against the Go vulnerability database. Allow network access for the database and tool downloads. Additional interactive UI tests require a logged-in desktop. Never test with a real profile or run a second copy against an open store. Use a separate macOS account for manual experiments.

Run `./Tests/ui.sh dock` on a logged-in Mac with Accessibility access to check closing and reopening the test window through the Dock and quitting with Command-Q.

The build keeps the latest verified app in `.build/products.noindex/`. An unsuccessful build leaves the previous version in place. Each run uses a private directory in `.build/work.noindex/` and removes it on exit, including on errors and handled interruptions. The `.noindex` directories keep development copies out of Spotlight. For one-off tasks, run `Packaging/with-build-work.sh command [args...]` and write temporary files to `$KOTLETTER_WORK`. Save any archives you want to keep outside that directory.

## Check search and folder counts

The release suite runs [SearchTests](Tests/SearchTests.swift) with two isolated mail stores. It covers the default profile search, folder filtering, results with identical local IDs in different accounts, paging, draft editing and clearing the query. The [Go tests](Transport/mailcore/search_scope_test.go) exercise the local queries.

For a manual check with synthetic accounts, press **⌘ K**, enter a shared subject and switch from **Entire profile** to **Current folder** and **All profiles**. Verify that the query stays in place and each cross-account result opens in the owning profile. In folder settings, compare the **Emails** column with the IMAP counts and toggle folders to check the total.

[Search examples](../README.md#search-downloaded-mail) · [Folder selection](../README.md#choose-folders-before-the-first-sync)

## Signing

A fresh machine builds with an ad hoc signature and direct Keychain access. No developer certificate or saved mail credentials are included in the source distribution.

For local development with a persistent signing identity, read [identity.sh](Packaging/identity.sh) and [vault.sh](Packaging/vault.sh). Use your own Keychain code-signing certificate. A configured Mac reads the 40-character public fingerprint from `~/Library/Application Support/KotLetter/Signing/identity.sha1`. Run `sh Packaging/vault.sh prepare` once for a new identity. Further builds verify and reuse the signed service. Keep the private key and the signing directory outside the source tree.

If your own OAuth registrations require client IDs, set `KOTLETTER_GOOGLE_CLIENT_ID` or `KOTLETTER_MICROSOFT_CLIENT_ID` at build time. Those values are visible in the resulting app. Never supply a client secret through them.

## Signed updates

The updater is optional and tied to the official GitHub repository. Source and Homebrew builds without an enrolled key keep the release link. For the release signer, run `sh Packaging/prepare-sparkle.sh` once after configuring the signing identity and Vault. This stores a separate Ed25519 key in Keychain and writes its public part to `Signing/sparkle.pub`. Back up the signing key securely. Forks need their own feed and release URLs.

The build verifies the SHA-256 of Sparkle 2.11.0. Set `KOTLETTER_SPARKLE_ARCHIVE` to an absolute local path to supply the tar.xz offline. Only the nested updater helper disables library validation. KotLetter verifies its code signature and nested code before launch.

Increase both the marketing version and build number for each release. Update `version` and the plain-text `changes` list in every `Resources/<language>.lproj/ReleaseNotes.json`. Run `python3 Tests/update-notes.py`, `./build.sh`, `sh Tests/sparkle.sh` and `sh Packaging/package-update.sh .build/update-X.Y.Z` from this directory. The signed feed includes every translation. Sparkle displays the one matching the language selected in KotLetter. Attach the signed ZIP and unchanged `appcast.xml` to the corresponding GitHub release before publishing it. Keep the DMG for first installs.

## Disk image

```sh
./package-dmg.sh .build/products.noindex/KotLetter.app .build/KotLetter-1.3.0-arm64.dmg
```

The script creates a temporary volume and uses Finder to arrange its contents. It requires a logged-in desktop and Finder automation permission. Local signatures do not provide Apple Developer ID distribution or notarization. For distribution outside your own Mac, plan signing and notarization separately.
