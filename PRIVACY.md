# Data handling

## Local storage

By default, KotLetter stores settings, local drafts and per-profile mail databases under `~/.config/kotletter/`. Mail and attachments can contain sensitive information. Protect the entire folder, exported files and backups. Keychain protects saved account credentials. It does not encrypt the SQLite databases.

The optional KotLetterVault service handles Keychain access on configured, signed builds. macOS can ask for permission when the app or its signing identity changes. Only approve access for a build you trust.

## Network requests

- From version 1.1.1, the app checks `api.github.com/repos/VeryaskinMax/KotLetter/releases/latest` once per day by default while running, or when you request a check. GitHub sees your IP address and ordinary HTTPS request metadata. No mail, profile information, cookies or access tokens are sent. Turn off automatic checks in **Settings → General** and click **Save**. Opening a release in your browser is a separate action.
- Connection checks, synchronization and sending contact the configured mail servers. Authentication can also involve your provider’s sign-in service.
- Ordinary drafts and their attachments can sync to the mapped drafts folder. Mailing drafts and their recipient lists stay local. Sending a mailing delivers separate messages through your provider.
- Remote images in messages load on request by default. An image host may learn your IP address and when you opened the message. Sender exceptions rely on addresses that can be forged.
- Sender icons are separate. KotLetter can request a website icon from the registrable domain of the sender and follow links to icon hosts. The lookup uses the domain. A host can see your IP address and request time even when message images are blocked.
- Changes to read status, moves and deletions can affect other clients. Review each profile’s folder synchronization settings before making changes.

Keep diagnostic reports private. Review logs, file paths, screenshots and exported messages for identifying data before sharing a bug report.
