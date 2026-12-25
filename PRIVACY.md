# Data handling

## Android and QR setup

The Android app stores downloaded mail and attachments in its private app storage. It uses Android Keystore to protect saved sign-in details. Removing the app deletes local data, including drafts that have not reached a mail server. Protect your phone with a screen lock. Check notification previews and avoid sharing screenshots that show account information.

When you remove a draft attachment or delete the draft, KotLetter queues its private copy for cleanup. It keeps shared copies in use by messages, other drafts and recovery copies. Open editors, mail sync and pending submissions can delay cleanup. Interrupted cleanup resumes when the profile reopens. The original file you selected on the phone stays where it was.

While the app process is alive, non-password fields such as server names, addresses and the signature may stay in memory across an app lock. Passwords and pairing codes are excluded from form recovery. If you lock the app during a QR import after pressing Apply, check the result after unlocking. If the process was stopped, check saved profiles and privacy settings before repeating setup.

App lock is optional. In **Settings → Privacy**, choose immediate locking or a delay of 30 seconds, one minute or five minutes. Opening the app after a restart requires Android authentication when the lock is on. Background sync continues. Notifications omit message previews and quick actions while the feature is enabled. Screenshot protection can also be enabled separately. On Android 8–12, locking KotLetter also blocks screenshots. The local mail database, drafts and attachments rely on Android app isolation and device storage protection. KotLetter adds no separate encryption to those files. The app excludes its files, databases and preferences from Android backup and device transfer rules.

Verify the host, port, connection security and login before re-entering a password for changed SMTP settings. This also applies when the SMTP server uses your IMAP password. PDF pages are rendered in an isolated Android process. Turning off online sender logos cancels pending downloads and starts clearing the logo cache. If deletion fails, KotLetter blocks cache access and new requests, shows a warning under Privacy and retries on startup. The retry flag contains no sender information. A site may already have received a request before cancellation.

Scanning a short-lived QR code pairs your phone with your Mac on the local network. The QR code contains connection and pairing information. Keep it private. Check that the confirmation codes match on both screens before approving the encrypted transfer. Passwords require a separate selection and authorization on the Mac. The phone checks selected credentials directly with the indicated mail servers. Review those servers first. Mail databases and attachments stay on the Mac. Android fetches its own copies from your provider after you start sync.

QR setup requires separate permission on the phone to relax remote image and logo restrictions. An unsaved review expires after two minutes in the background. Previously deferred profiles remain available for setup.

The camera is used to scan the code. You can also choose a local QR image. Treat saved QR images like other private account information.

## Android updates

Official Android builds check public GitHub releases on app open at most once a day by default. Turn this off in **Settings → App updates**. You can still check manually. GitHub sees network request information such as your IP address. The updater sends no mail, profile data or sign-in credentials. It downloads an APK into the app cache only on request. KotLetter checks the file size, SHA-256 digest, package, version and signing certificate before requesting installation through Android.

## Mac storage

By default, KotLetter stores settings, local drafts and per-profile mail databases under `~/.config/kotletter/`. Mail and attachments can contain sensitive information. Protect the entire folder, exported files and backups. Keychain protects saved account credentials. It does not encrypt the SQLite databases.

Before the first connection with a legacy saved password, verify the IMAP and SMTP servers for each profile. The approved hosts, ports and encryption modes are stored with the credentials in Keychain. Downloaded mail stays available if you decline. After an interrupted profile deletion, KotLetter retains the profile and credential identifiers to retry local cleanup on startup or from Settings. During a password change, KotLetter records only the identifiers needed to retry cleanup of inactive Keychain entries. It does not remove local mail when cleaning up these entries. Copies in backups or previous storage locations must be managed separately.

The optional KotLetterVault service handles Keychain access on configured, signed builds. macOS can ask for permission when the app or its signing identity changes. Only approve access for a build you trust.

When you restore settings from a backup, KotLetter pauses mail sync and disables online sender logos. Remote images load on request unless the backup has **Never load images** selected. That stricter setting stays in effect. A normal update keeps your current choices.

After recovery, opening local mail keeps read status changes on your Mac and skips automatic downloads of original messages. This protection persists across restarts until you resume sync for each profile. You can still request a download or a folder refresh explicitly. A regular pause continues to allow read status updates and automatic retrieval of original messages.

KotLetter keeps the identifiers of profiles, current Keychain entries and entries awaiting cleanup in `settings/credential-index.json`. This owner-only file contains no plaintext usernames, passwords or tokens. To check the original IMAP username after a missing entry, KotLetter stores a SHA-256 digest of the profile ID, server name and username in the settings and index. Treat these files and their backups as private. A digest can be used to check guesses about a username.

Starting with build 38, the live settings and index retain the IDs of removed profiles so that older backups cannot bring them back. Interrupted profile removals also retain a reference to the Keychain entry. When the current index records a profile removal, restoring an older backup skips that profile. If removal was interrupted, review the local database ID in Settings → Mail Profiles and confirm removal of the remaining local data and Keychain entry. An unexpectedly missing database still stops recovery. Without the current settings or index, KotLetter cannot infer prior deletions from a backup. Earlier builds did not record completed removals.

Starting with build 39, KotLetter stores a local SHA-256 digest of the volume UUID, directory number and directory creation time in the settings folder. Pending removals and the live index also contain that digest. It lets KotLetter verify the attachment folder before cleanup even when another drive appears at the same path. If the attachment drive is disconnected, KotLetter keeps the removal pending. Reconnect the original drive and retry cleanup in Mail Profiles or restart KotLetter. For each unfinished removal from an earlier build, check the profile ID and attachment folder, then confirm once. After recovery, unfinished removals still require separate confirmation. KotLetter cannot automatically retry a removal that an earlier build already recorded as complete.

Build 41 records approval with the attachment folder identifier. You must confirm a separate folder once if an earlier version stored only its identifier. Each old pending profile removal still needs its own confirmation. Drafts refer to received attachments by the source profile and file key. Older drafts resolve these references inside the current verified folder. For operations involving attachments, KotLetter keeps the verified folder open and passes its device and directory numbers to the local mail component for a second check. These numbers stay on the Mac. A different drive at the same path cannot take over pending cleanup for a confirmed folder.

Recovery ignores historical password references and deletion instructions. A healthy settings file can rebuild the index. Without current references during emergency recovery, mail stays offline until you sign in again. If the original username cannot be verified, keep the local mailbox and add a separate profile. A temporary Keychain error leaves the saved reference intact.

Profiles absent from the backup keep their current Keychain references separately. New credentials include the email address and provider in Keychain so you can restore the matching local mailbox offline from Settings. Restoring requires a valid local database and enough information in the saved entry. You can also confirm deletion of just the retained Keychain entry. Local mail stays on your Mac.

## Network requests

- From version 1.1.1, the app checks `api.github.com/repos/VeryaskinMax/KotLetter/releases/latest` once per day by default while running, or when you request a check. GitHub sees your IP address and ordinary HTTPS request metadata. No mail, profile information, cookies or access tokens are sent. Turn off automatic checks in **Settings → General** and click **Save**. Opening a release in your browser is a separate action.
- Connection checks, synchronization and sending contact the configured mail servers. Authentication can also involve your provider’s sign-in service.
- Ordinary drafts and their attachments can sync to the mapped drafts folder. Mailing drafts and their recipient lists stay local. Sending a mailing delivers separate messages through your provider.
- Remote images in messages load on request by default. An image host may learn your IP address and when you opened the message. Approval in this mode applies only to the current message. Previously saved sender addresses are kept for review and removal. They cannot authorize downloads.
- Online sender icons are off by default. If enabled, KotLetter can request a website icon from the registrable domain of the sender and follow links to icon hosts. The lookup uses the domain. A host can see your IP address and request time when you view the list. Disabling online icons or choosing never to load remote images stops ongoing icon downloads. This cannot retract requests a host has already received.
- Changes to read status, moves and deletions can affect other clients. Review each profile’s folder synchronization settings before making changes.

Keep diagnostic reports private. Review logs, file paths, screenshots and exported messages for identifying data before sharing a bug report.
