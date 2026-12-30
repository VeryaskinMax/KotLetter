<p align="center"><img src="assets/kotletter.png" width="88" alt=""></p>
<h1 align="center">KotLetter</h1>
<p align="center">Email for Mac and Android. Manage multiple accounts, search downloaded mail offline and set up your phone with a QR code.</p>
<p align="center"><strong>English</strong> · <a href="README.ru.md">Русский</a> · <a href="https://github.com/VeryaskinMax/KotLetter/releases/tag/v1.3.2">Mac 1.3.2</a> · <a href="https://github.com/VeryaskinMax/KotLetter/releases/tag/android-v1.3.4">Android 1.3.4</a> · <a href="LICENSE">MIT</a></p>
<p align="center"><a href="https://github.com/VeryaskinMax/KotLetter/releases/download/v1.3.2/KotLetter-1.3.2-arm64.dmg">Mac · DMG</a> · <a href="https://github.com/VeryaskinMax/KotLetter/releases/download/android-v1.3.4/KotLetter-1.3.4-arm64.apk">Android · APK</a> · <a href="#qr">QR setup</a></p>

![Two demo accounts, a compact inbox and a three-message conversation in KotLetter](docs/screenshots/inbox-en.png)

KotLetter connects directly to your mail providers. Pick the folders you want to sync, find downloaded mail offline and keep the message you are writing open while you search. The screenshots show the actual app with fictional profiles and messages.

## KotLetter for Android

**Android 8.0 or later · ARM64 · English and Russian**

[Download the 1.3.4 APK](https://github.com/VeryaskinMax/KotLetter/releases/download/android-v1.3.4/KotLetter-1.3.4-arm64.apk) · [Checksums](https://github.com/VeryaskinMax/KotLetter/releases/download/android-v1.3.4/SHA256SUMS)

Open folders across accounts from the sidebar. Select multiple messages, swipe to move mail, follow a conversation or find more messages from the same sender. Choose a sending account, format your reply and preview attachments before you send.

<p align="center">
<img src="docs/screenshots/android-inbox-en.png" width="31%" alt="Inbox and filters on Android">
<img src="docs/screenshots/android-reader-en.png" width="31%" alt="Reading a message with an attachment">
<img src="docs/screenshots/android-compose-en.png" width="31%" alt="Reply editor">
</p>

Open the APK on your phone and confirm installation. Choose **Add profile**, test IMAP and SMTP, then select your folders. If you already use KotLetter on a Mac, you can copy your setup instead.

**New in Android 1.3.4.** Touch and hold a folder such as Newsletters and choose **Move all messages to Trash**. Check the account, folder and message count. The command covers downloaded messages on every page of that folder, regardless of filters. The folder, its subfolders and messages that arrive after the count stay in place.

**Updating Android.** If you have the public 1.3.0 build, install the 1.3.4 APK over it once. Starting with 1.3.1, open **Settings → App updates → Check for updates**. You can also open App updates from the welcome screen before sign-in. When a new version appears, tap **Download update**. Once the file is verified, confirm installation in Android. The first time, Android may ask you to allow installs from KotLetter. Return to the app after granting permission. Reopen KotLetter after installation.

**Protect your mail.** Open **Settings → Privacy → Lock KotLetter** to require your device screen lock or supported biometrics. Choose when to lock after leaving the app. While the feature is enabled, sync continues and notifications hide message details and quick actions. You can also block screenshots. Check the outgoing server before re-entering a password after an SMTP change. QR setup keeps stricter image and logo settings on your phone unless you explicitly allow broader access.

KotLetter checks GitHub when you open the app, at most once a day. A dot on the settings icon indicates an available update. Turn off automatic checks in App updates if you prefer. The APK downloads only at your request.

Local test builds use a different signing certificate. Save any unsynced drafts before switching builds. Uninstalling the app erases its local data.

<details><summary>APK signing certificate fingerprint (SHA-256)</summary>

`2f677f7d7e6167b121f0b10f7f639c123f9a1009359f651f90a0bb355bde5056`

</details>

<a id="qr"></a>
## Copy settings from Mac to Android with a QR code

<img align="right" src="docs/screenshots/android-transfer-en.png" width="210" alt="Transfer from computer on Android">

1. Connect both devices to the same trusted Wi-Fi network. On your Mac, open **Settings → Transfer to Android**. Choose profiles, folders, rules and general settings. Password transfer is off by default and can be enabled per account.
2. Click **Show QR code**. Within two minutes, choose **Transfer from computer → Scan QR code** on the Android welcome screen or in Settings. Point the camera at the code.
3. Compare the short codes on both screens. Confirm on your phone and Mac only if they match. Cancel if they differ.
4. If you selected passwords, check the accounts and servers on your phone. Tap **Get passwords and test connections** and approve the macOS authentication prompt. You can also skip passwords and sign in later.
5. Review the settings on your phone and tap **Apply**. Select accounts and tap **Download mail**. For deferred sign-in, choose **Continue setup** without scanning again.

<br clear="all">

**Your Mac keeps all profiles, mail and passwords.** Settings are copied once. Your phone downloads messages and attachments directly from your mail provider. If the phone reads the code but cannot connect, check local network access, app permissions and VPN settings, then generate a fresh code.

## Install on a Mac

**macOS 14 or later · Apple Silicon · English and Russian**

[Download the 1.3.2 disk image](https://github.com/VeryaskinMax/KotLetter/releases/download/v1.3.2/KotLetter-1.3.2-arm64.dmg) · [Checksums](https://github.com/VeryaskinMax/KotLetter/releases/download/v1.3.2/SHA256SUMS) · [Homebrew](#homebrew) · [Build from source](#build-from-source)

**New in macOS 1.3.2.** Right-click a folder in the sidebar and choose **Move All Emails to Trash**. Review the account, path and email count before confirming. The next sync moves downloaded emails from every page of that folder, including any hidden by filters. The folder and the contents of its subfolders stay in place.

### First launch from the DMG

KotLetter uses a local signing certificate. Apple has not notarized this build and it has no Developer ID signature.

1. Download the DMG and `SHA256SUMS` from the same release. In their directory, run the command below. Proceed only if it prints `OK` and you trust the source. A checksum confirms that the download matches the release.

   ```sh
   grep '  KotLetter-1.3.2-arm64.dmg$' SHA256SUMS | shasum -a 256 -c -
   ```

2. Quit any running copy, open the disk image, drag **KotLetter** into **Applications** and launch it from there.
3. If macOS cannot verify the developer, dismiss the warning. Open **System Settings → Privacy & Security**, scroll to **Security** and click **Open Anyway** next to KotLetter. Authenticate if prompted and confirm **Open**. The option appears after a launch attempt.
4. If macOS reports damage or malware, stop. Keep Gatekeeper enabled. See [Apple’s guidance](https://support.apple.com/en-us/102445).

### Homebrew

To build locally from the release source, install the Apple Command Line Tools (`xcode-select --install`) and [Homebrew](https://brew.sh/). Review the [formula](https://github.com/VeryaskinMax/KotLetter/blob/main/Formula/kotletter.rb) before trusting it. The build downloads Go modules and checks the source ZIP against its SHA-256 digest.

```sh
brew tap veryaskinmax/kotletter https://github.com/VeryaskinMax/KotLetter.git
brew install --build-from-source veryaskinmax/kotletter/kotletter
kotletter
```

If Homebrew asks for trust, approve just this formula with `brew trust --formula veryaskinmax/kotletter/kotletter` and repeat the install. Quit other copies before launching. Homebrew keeps the app in its own directory. This ad hoc build uses Keychain directly, so macOS may request access again after an upgrade.

### Keeping KotLetter in the Dock

The red close button and **⌘W** close the main window. KotLetter stays in the Dock and keeps checking mail according to your profile settings. Click the KotLetter icon in the Dock to bring the window back. Press **⌘Q** to quit.

### Updates

If you installed KotLetter 1.2.1 or later from the official DMG, you can update directly in the app without downloading another disk image.

**If you are updating from 1.2.1–1.2.4**, once the update window appears, save any changes in Settings and close Settings with × before clicking **Install and Relaunch**. You can also start the update from the toolbar with Settings closed. Starting with 1.2.5, KotLetter closes Settings before starting the updater.

1. Choose **KotLetter → Check for Updates…** or wait for the daily check. When an update is available, click its version number in the toolbar or under **Settings → General**.
2. Review the changes before downloading. Release notes are included starting with 1.2.3. When you update from KotLetter 1.2.2 or later, the dialog and notes use the language selected in KotLetter. Version 1.2.1 may show the dialog in English.
3. Wait for outgoing messages to finish sending. Click **Install Update**. When the download finishes, click **Install and Relaunch**.

While running, KotLetter checks GitHub once a day for stable releases. To disable automatic checks, clear **Check for updates daily** under **Settings → General** and click **Save**. You can still check manually at any time. Sparkle verifies the signatures of the update feed and archive. You do not need a GitHub token or your own signing keys.

- **Version 1.2.0 and earlier**. Download and verify the [latest DMG](https://github.com/VeryaskinMax/KotLetter/releases/latest) once, quit KotLetter and replace the app in **Applications**. Builds without Sparkle open the release page.
- **Homebrew**. Quit KotLetter, run `brew update`, then run `brew upgrade --build-from-source veryaskinmax/kotletter/kotletter`.

### Add an account

1. Go to **Settings → Mail Profiles → Add Profile**. Enter an address, review the suggested servers and follow your provider’s sign-in instructions.
2. Click **Check Connection** to test IMAP and SMTP. Choose which folders to sync, map them to local folders, then click **Save Profile**.

Presets cover Gmail, Outlook.com, Yandex Mail, Mail.ru and iCloud Mail. Choose custom IMAP/SMTP for other providers. Some services require an app password or OAuth. This build ships without Google or Microsoft OAuth client IDs. See the [build guide](macos/README.md) if your account requires OAuth.

### Choose folders before the first sync

The **Emails** column shows each folder’s count on the server. Select or clear folders to see the total change immediately. A dash means the server did not provide a count. If only some counts are known, the total shows a lower bound. A message with several Gmail labels can count towards more than one folder.

![Five of seven folders selected for sync, with 1,772 emails in total](docs/screenshots/folders-en.png)

## Search downloaded mail

Press **⌘ K** and type a name, address or phrase. KotLetter checks the sender, To and Cc fields, subject and message text on your Mac. You can search offline. Messages that have yet to download will appear in searches after they sync.

| Scope | Where KotLetter looks |
| --- | --- |
| **Entire profile** (default) | All local folders of the active account, including subfolders, Drafts, Spam and Trash. |
| **Current folder** | Just the open folder. In Unread or a label, the first menu option searches that view. |
| **All profiles** | Downloaded mail across accounts, including paused profiles. Each result shows the profile and folder. |

For example, search for **Atlas** and choose **All profiles** next to the query to find both a work project and a personal invitation. Opening a result activates its account and keeps the results visible. A draft opens in the editor.

![Six results for Atlas across North Studio and Personal, with the selected message open](docs/screenshots/search-en.png)

Switching scope keeps your query and clears the selection. Choose one profile or folder for bulk actions. Clear the query to return to the regular list.

## Reading and organizing mail

- **Profiles.** Drag a profile name to reorder the sidebar. Collapse a profile and click its unread counter to see unread messages across its folders. Drafts, Spam and Trash do not contribute to the Dock badge.
- **Conversations.** Expand a thread in the list, open a particular reply or select the whole conversation, including your own replies. Other messages from the same sender appear below the reader and load in batches as you scroll.
- **Layout.** Drag either divider to resize the panels. Close the reader to give the list more space for senders, subjects and previews.
- **Button size on Mac.** Go to **Settings → General → Button size**, choose **Compact**, **Regular** (default) or **Large**, then click **Save**.
- **Rules and labels.** Flag messages, give them colored labels or move a selection. When you create a sender rule during a move, you can also apply it to existing mail and follow the progress. Scope folder changes separately for each account.

![Full-width inbox with thread counts, flagged messages and labels](docs/screenshots/list-en.png)

## Writing and sending

Choose **Compose** to write a single message or start a mailing. The current profile supplies the default sender. Change it in the composer when you need to send from another account.

![Dark mode showing a formatted message and its sender selector](docs/screenshots/compose-en.png)

| Task | How KotLetter handles it |
| --- | --- |
| Write a reply | Address suggestions match email addresses as you type. Add headings, lists, links, text colors and a profile signature. Drag the bottom edge to resize the editor. |
| Work with files | Paste an image and drag to resize it. Use Quick Look to inspect supported attachments before sending or while reading. |
| Continue later | Ordinary drafts can sync with attachments to the mapped server folder. Reopen a reply draft to see the original message underneath. |
| Send a mailing | Paste recipients or import TXT, CSV or the first sheet of an XLSX file. Review invalid addresses and duplicates, preview personalized greetings and send a separate message to each recipient. |
| Check results | Pause or resume a mailing and review individual sending results. A successful SMTP submission does not confirm the recipient read the message. Mailing drafts and recipient lists stay on the Mac. |

## Sync and privacy

Reorder folders and edit local folders during sync. Server changes wait in the profile’s queue until the current sync finishes.

If the server rejects an individual message with `NO [UNAVAILABLE]`, KotLetter continues with the rest and excludes that message from sync progress. Start a manual sync to retry it.

KotLetter uses IMAP IDLE for inbox changes where supported, with periodic checks and reconnection after interruptions. Each account syncs independently. Read status, message moves and deletions can affect other devices. Check each profile’s folder settings before making bulk changes.

The default data directory is `~/.config/kotletter/`. Saved credentials use macOS Keychain. Local mail databases and exported files are separate from the Keychain, so protect them and their backups.

**Upgrading from 1.2.3 or earlier** — Before connecting with a saved password, check the IMAP and SMTP hosts, ports and encryption shown for each profile. Confirm only servers you recognize. If you choose to stay offline, downloaded mail remains available. Open the profile in Settings to confirm later. A change to either server requires a new password for that server.

Remote images load on request by default. The choice applies to the current message. Older sender lists are kept for review and removal only. Online sender icons are off by default. Turning off online icons or choosing **Never** stops ongoing icon downloads. See [Privacy](PRIVACY.md).

When you restore settings from a backup, KotLetter turns off online sender icons. Remote images load on request. If you selected **Never load images** in the backup, that setting stays in effect.

After recovery you can read downloaded mail locally. KotLetter keeps read status changes on your Mac and skips automatic downloads of original messages until you resume sync for each profile. You can still download a message explicitly. An ordinary pause works as before.

During recovery KotLetter uses only current Keychain references. If they are missing, mail stays offline. To sign in again, use the original IMAP username. If KotLetter cannot verify it, keep your local mail and add a separate profile. Profiles added after the backup can be restored offline from Settings when their current Keychain entries contain the necessary account details.

When the current index records a profile removal, restoring an older backup skips that profile. If removal was interrupted, review the local database ID in Settings → Mail Profiles and confirm removal of the remaining local data and Keychain entry. An unexpectedly missing database still stops recovery.

If you keep attachments separately, connect the original drive and confirm the folder once when prompted. Builds 39 and 40 did not record whether you approved the folder, so you will be asked again. You can cancel and confirm later in Settings → Mail Profiles. Downloaded messages remain readable. Until KotLetter verifies the original folder, it pauses operations that need attachments and keeps pending cleanup tasks for both profiles and deselected folders. Reconnect the drive and restart KotLetter to retry both. Existing drafts now use the current attachment folder after a move. Files you added manually still need to be available at their original paths.

If the attachment drive is disconnected, KotLetter keeps the removal pending. Reconnect the original drive and retry cleanup in Mail Profiles or restart KotLetter. For each unfinished removal from an earlier build, check the profile ID and attachment folder, then confirm once. After recovery, unfinished removals still require separate confirmation.

For messages over 32 MiB, KotLetter keeps the headers and offers a manual download up to 128 MiB. Use webmail for larger messages. If the decoded text exceeds 4 MiB or there are more than 512 parts, the original message is available as an EML attachment. KotLetter applies the macOS quarantine attribute to saved mail attachments and temporary copies for Quick Look.

## Technology

| Component | Implementation |
| --- | --- |
| Desktop interface | Swift, SwiftUI and AppKit. The [workspace](macos/Sources/KotLetter/App.swift) hosts the sidebar, list, reader and composer. |
| Message display | WebKit for HTML mail and rich text editing, Quartz Quick Look for file previews. |
| Mail worker | A separate [Go process](macos/Transport/main.go) runs the [mailcore package](macos/Transport/mailcore/command.go) for IMAP, SMTP and MIME. The [Swift bridge](macos/Sources/KotLetter/Bridge.swift) exchanges JSON over local pipes. |
| Local storage | [SQLite](macos/Transport/mailcore/store.go) via go-sqlite3 and CGO, with a separate mail database per profile. |
| Credentials | Security.framework and macOS Keychain. Configured signed builds use the [KotLetterVault XPC service](macos/Sources/Vault/Service.swift). |
| Languages | English by default. Choose **Settings → General → Language** to switch to Russian. Both language catalogs are checked during the build. |

## Build from source

**Android.** Open [android](android/) in Android Studio. Install Go 1.26.12, Android SDK 37.1, Build Tools 37.0.0 and NDK 30.0.16248370. Run `./gradlew :app:assembleDebug` from `android`. Gradle builds the shared Go core. [Build and test guide in Russian](android/README.md) · [Android third-party notices](android/app/src/main/assets/ThirdPartyNotices.txt)

**macOS.** Install Apple Command Line Tools with the macOS SDK, Go 1.26.12 and Python 3.10 or newer. Keep CGO enabled. The first build downloads the dependencies pinned in [go.mod](macos/Transport/go.mod).

```sh
git clone https://github.com/VeryaskinMax/KotLetter.git
cd KotLetter/macos
./build.sh
sh Packaging/sign-app.sh verify .build/products.noindex/KotLetter.app
```

Quit any running copy before using `open .build/products.noindex/KotLetter.app`. Two copies under the same macOS user can share a mail store. Use a separate macOS account for manual testing.

Run `./Tests/release.sh` from `macos/` for localization checks, Go tests with the race detector, and Swift regression tests using isolated fixtures. The [build guide](macos/README.md) covers signing and packaging.

## Contributing

See [Contributing](CONTRIBUTING.md) for local secret checks and tests, the [translation guide](macos/LOCALIZATION.md) for adding languages, and [Security](SECURITY.md) for private reports. Please use synthetic mail and remove identifying details from screenshots and logs.

[Release notes](CHANGELOG.md) · [MIT license](LICENSE) · [Third-party notices](macos/Resources/ThirdPartyNotices.txt)
