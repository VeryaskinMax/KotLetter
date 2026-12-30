# KotLetter 1.3.2 for macOS and 1.3.4 for Android

December 30, 2026

- Right-click a folder on Mac or touch and hold it on Android to move all downloaded mail in that folder to Trash. The command works in custom folders, Inbox, Sent and Spam.
- Review the account, folder path and count before confirming. The move covers all pages regardless of filters. The folder, its rules, messages in subfolders and later arrivals stay in place.
- If multiple server folders share the Trash name, KotLetter asks you to choose a single destination in the profile settings.

## KotLetter 1.3.1 for macOS

- Buttons and click targets are larger by default in the message list, reader, editor and other panels.
- Preview Compact, Regular or Large buttons in Settings → General → Button size. Message fonts stay the same.
- Narrow panes wrap actions onto another row or switch to icons with tooltips.

## KotLetter 1.3.3 for Android

- Reclaim unreferenced draft attachments after editing, deleting or discarding a draft. Retain shared files and retry interrupted cleanup.
- Finish applying QR settings across app lock and show the result when you return.
- Hide cached sender logos while cleanup is pending. Retry on startup or in Privacy.
- Resume profile setup after unlocking without restoring passwords or pairing codes. Mac remains on 1.3.0.

## KotLetter 1.3.2 for Android

- Optionally lock KotLetter using Android authentication, choose a delay and restrict screenshots. App lock hides mail previews and notification actions while background sync continues.
- Confirm changes to SMTP sign-in settings with a freshly entered password. Review any increase in remote image or logo access separately during QR setup. Unsaved transfer reviews expire after two minutes in the background.
- Cancel sender logo requests when disabled. Render PDFs in an isolated process and tighten backup and device transfer exclusions.
- Verify the Gradle distribution and build dependencies with SHA-256. Mac remains on 1.3.0.

## KotLetter 1.3.1 for Android

- Check for updates from the welcome screen or Settings. The optional automatic check runs on app open at most once a day.
- Download an update with progress and cancellation. KotLetter checks the APK and its signature before Android asks you to approve installation.
- Install this APK over the public 1.3.0 build once to enable in-app updates. Mac stays on 1.3.0.

## KotLetter 1.3.0

- First public Android release for ARM64 phones running Android 8.0 or later. Read mail offline, search across accounts, manage folders and rules, write rich text replies and preview attachments.
- Set up Android over local Wi-Fi by scanning a QR code in Mac settings. Select profiles, folder mappings and rules. Authorize password transfer separately or sign in later.
- Mac and Android share the Go mail core. Send messages while syncing and see read status, stars and moves across devices sooner.
- Check local storage usage in Diagnostics and configure how long to keep messages in Spam and Trash.

## KotLetter 1.2.6

- Closing the main window with the red button or ⌘W keeps KotLetter running in the Dock. Active profiles continue to sync. Click the Dock icon to reopen the window or press ⌘Q to quit.

## KotLetter 1.2.5

- When updating from 1.2.1–1.2.4, save your changes and close Settings before clicking **Install and Relaunch**.
- Updates started in 1.2.5 now wait for Settings to close so macOS can quit and relaunch KotLetter. If you have unsaved changes, save them before starting the update.

## KotLetter 1.2.4

- Check both mail servers once per existing password-based profile. Downloaded mail remains available offline until you approve.
- Approve remote images per message in on-request mode. Previous sender lists remain visible. Downloading logos from websites is now opt-in. Turning it off stops ongoing downloads.
- Restoring settings from a backup disables online logos and automatic image loading. A saved “Never load images” setting stays in effect.
- After recovery, read status changes stay local and automatic downloads of original messages wait until you resume sync for each profile. An ordinary pause works as before.
- Recovery ignores old password references and checks the original IMAP username on sign-in. If current references are unavailable, mail stays offline. Profiles added after the backup can be restored separately from Settings when their Keychain entries contain the required details.
- Recovery skips profiles recorded as removed. Confirm any interrupted profile removal separately in Mail Profiles after recovery.
- Profile removal waits for the original attachment drive and folder. Confirm each unfinished removal from earlier builds once after checking the profile ID and folder path.
- Confirm a separate attachment folder once after upgrading from an earlier build. KotLetter checks the folder before reading, saving or deleting attachments. Cleanup for deselected folders waits for the original drive. Drafts keep access to received attachments after a move, and cleanup preserves files still used by drafts.
- Download messages larger than 32 MiB manually, up to 128 MiB. The original EML remains available when text or part counts exceed display limits.
- Saved mail attachments and Quick Look copies carry the macOS quarantine attribute. Local files have stricter permissions. KotLetter retries cleanup after interrupted profile removal or password changes.
- Updated Go, SQLite and mail worker dependencies. Release checks now include govulncheck.

## KotLetter 1.2.3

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
