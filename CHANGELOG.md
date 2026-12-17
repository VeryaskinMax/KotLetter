# KotLetter 1.2.3

- Read release notes in the update window before downloading. When updating from 1.2.2 or later, Sparkle shows the notes in the language selected in KotLetter.

## KotLetter 1.2.2

- Sparkle now uses the language you selected in KotLetter for update dialogs, even when macOS uses another language. The change takes effect after you install 1.2.2.

## KotLetter 1.2.1

- Click the version number in the toolbar or General settings to download a signed update and restart KotLetter. Install this release manually from the DMG to enable future in-app updates.
- The updater checks the signed feed, release version, archive signature and architecture. KotLetter saves pending draft edits and checks for active sends before restarting.
- Homebrew and source builds without Sparkle keep the GitHub release link.

## KotLetter 1.2.0

- Press **⌘ K** to search downloaded mail across the active profile by default. Switch to the current folder or all profiles without retyping your query. Cross-profile results show the account and folder and open in the right account.
- See server message counts and a live total for the folders selected for sync.
- Reorder and edit local folders while syncing. Server changes run in order once the profile finishes syncing.
- An isolated IMAP `NO [UNAVAILABLE]` no longer blocks the rest of the import. Progress excludes skipped messages. A manual sync retries them.

## KotLetter 1.1.1

- Check for stable releases from the KotLetter menu or enable daily GitHub checks in General settings (on by default). Downloads and installation stay manual. No access token is required.
- Install from a checksum-pinned source archive using the project's Homebrew formula.
- Both installation guides explain first launch on macOS, including how to verify the locally signed disk image.

## KotLetter 1.1.0

- English is the default interface language. Switch between English and Russian under **Settings → General → Language**.
- The build checks that interface strings, placeholders and mail worker messages are available in both languages.
- This source distribution includes the native macOS client, the Go mail worker, tests and build scripts. It uses initials when no sender icon is available.
- Updates are manual. No repository access token is required to use the mail client.
- Source releases include license notices and checks for accidental credential disclosure.
