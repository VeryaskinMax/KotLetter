<p align="center"><img src="assets/kotletter.png" width="88" alt=""></p>
<h1 align="center">KotLetter</h1>
<p align="center">A native macOS mail client for multiple IMAP accounts, with local search and a separate inbox for each profile.</p>
<p align="center"><strong>English</strong> · <a href="README.ru.md">Русский</a> · <a href="https://github.com/VeryaskinMax/KotLetter/releases/tag/v1.1.1">Release 1.1.1</a> · <a href="LICENSE">MIT</a></p>

![Two demo accounts, a compact inbox and a three-message conversation in KotLetter](docs/screenshots/inbox-en.png)

KotLetter connects directly to your mail providers. Pick the folders you want to sync, find downloaded mail offline and keep the message you are writing open while you search. The screenshots show the actual app with fictional profiles and messages.

## Install on a Mac

**macOS 14 or later · Apple Silicon · English and Russian**

[Download the 1.1.1 disk image](https://github.com/VeryaskinMax/KotLetter/releases/download/v1.1.1/KotLetter-1.1.1-arm64.dmg) · [Checksums](https://github.com/VeryaskinMax/KotLetter/releases/download/v1.1.1/SHA256SUMS) · [Homebrew](#homebrew) · [Build from source](#build-from-source)

### First launch from the DMG

KotLetter uses a local signing certificate. Apple has not notarized this build and it has no Developer ID signature.

1. Download the DMG and `SHA256SUMS` from the same release. In their directory, run the command below. Proceed only if it prints `OK` and you trust the source. A checksum confirms that the download matches the release.

   ```sh
   grep '  KotLetter-1.1.1-arm64.dmg$' SHA256SUMS | shasum -a 256 -c -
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

### Updates

From 1.1.1, KotLetter checks GitHub for a stable release once a day while running. Disable this in **Settings → General** and click **Save**, or check manually with **KotLetter → Check for Updates…**. No token is required. The app opens the release page only when you ask. It never downloads or installs an update in the background.

- **DMG** — download and verify the new image, quit KotLetter and replace the app in **Applications**. On 1.1.0, get the first update from [Releases](https://github.com/VeryaskinMax/KotLetter/releases/latest).
- **Homebrew** — quit KotLetter, run `brew update` and then `brew upgrade --build-from-source veryaskinmax/kotletter/kotletter`.

### Add an account

1. Go to **Settings → Mail Profiles → Add Profile**. Enter an address, review the suggested servers and follow your provider’s sign-in instructions.
2. Click **Check Connection** to test IMAP and SMTP. Choose which folders to sync, map them to local folders, then click **Save Profile**.

Presets cover Gmail, Outlook.com, Yandex Mail, Mail.ru and iCloud Mail. Choose custom IMAP/SMTP for other providers. Some services require an app password or OAuth. This build ships without Google or Microsoft OAuth client IDs. See the [build guide](macos/README.md) if your account requires OAuth.

## Reading and organizing mail

- **Profiles.** Drag a profile name to reorder the sidebar. Collapse a profile and click its unread counter to see unread messages across its folders. Drafts, Spam and Trash do not contribute to the Dock badge.
- **Conversations.** Expand a thread in the list, open a particular reply or select the whole conversation, including your own replies. Other messages from the same sender appear below the reader and load in batches as you scroll.
- **Search and layout.** Press **⌘ K** to search the current folder. Search results stay in the list while you read or write. Drag either divider to resize the panels. Closing the reader gives the list more space for senders, subjects and previews.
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

KotLetter uses IMAP IDLE for inbox changes where supported, with periodic checks and reconnection after interruptions. Each account syncs independently. Read status, message moves and deletions can affect other devices. Check each profile’s folder settings before making bulk changes.

The default data directory is `~/.config/kotletter/`. Saved credentials use macOS Keychain. Local mail databases and exported files are separate from the Keychain, so protect them and their backups.

Remote images inside messages load on request by default. You can allow them once, trust a sender, or choose to always or never load them. Sender website icons use a separate lookup that can contact the sender’s domain. See [Privacy](PRIVACY.md) for details.

## Technology

| Component | Implementation |
| --- | --- |
| Desktop interface | Swift, SwiftUI and AppKit. The [workspace](macos/Sources/KotLetter/App.swift) hosts the sidebar, list, reader and composer. |
| Message display | WebKit for HTML mail and rich text editing, Quartz Quick Look for file previews. |
| Mail worker | A separate [Go process](macos/Transport/main.go) handles IMAP, SMTP and MIME. The [Swift bridge](macos/Sources/KotLetter/Bridge.swift) exchanges JSON over local pipes. |
| Local storage | [SQLite](macos/Transport/store.go) via go-sqlite3 and CGO, with a separate mail database per profile. |
| Credentials | Security.framework and macOS Keychain. Configured signed builds use the [KotLetterVault XPC service](macos/Sources/Vault/Service.swift). |
| Languages | English by default. Choose **Settings → General → Language** to switch to Russian. Both language catalogs are checked during the build. |

## Build from source

Install Apple Command Line Tools with the macOS SDK, Go 1.26.1 and Python 3.10 or newer. Keep CGO enabled. The first build downloads the dependencies pinned in [go.mod](macos/Transport/go.mod).

```sh
git clone https://github.com/VeryaskinMax/KotLetter.git
cd KotLetter/macos
./build.sh
sh Packaging/sign-app.sh verify .build/KotLetter.app
```

Quit any running copy before using `open .build/KotLetter.app`. Two copies under the same macOS user can share a mail store. Use a separate macOS account for manual testing.

Run `./Tests/release.sh` from `macos/` for localization checks, Go tests with the race detector, and Swift regression tests using isolated fixtures. The [build guide](macos/README.md) covers signing and packaging.

## Contributing

See [Contributing](CONTRIBUTING.md) for local secret checks and tests, the [translation guide](macos/LOCALIZATION.md) for adding languages, and [Security](SECURITY.md) for private reports. Please use synthetic mail and remove identifying details from screenshots and logs.

[Release notes](CHANGELOG.md) · [MIT license](LICENSE) · [Third-party notices](macos/Resources/ThirdPartyNotices.txt)
