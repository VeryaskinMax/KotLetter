# KotLetter localization

English is the default even when macOS uses another language. The choice is saved in the app’s preferences under `KotLetterLanguage` when the user saves General settings. All profiles use the same interface language. Changing it requires no database migration.

## Changing text

1. Add a descriptive key to **every** `Resources/<code>.lproj/Localizable.strings` file. Keep one quoted UTF-8 entry per line. Use `L("key")` in Swift and `Catalog.javascript("key")` for editor JavaScript.
2. Translate complete sentences. Number variable parts as `{0}`, `{1}` and so on. For example, `L("count.of", shown, total)` produces “20 of 1000” in English and “20 из 1000” in Russian. The order can vary. Use `MailStyle.count` for message counts and `Date.mailDate` for localized dates.
3. Keep stable identifiers in the database, rules, folder mappings, selection state and worker requests. Use `Profile.displayFolder` for sidebar labels and `folderTitle` for system names. Preserve user text and server paths. Store a mailing’s greeting template in the draft so a later language change cannot alter queued mail.
4. Map diagnostic strings from the Go worker in every `Worker.strings`. Preserve the original protocol keys and format placeholders. Translate only known diagnostic fields. Keep existing keys for older reports. Add a test to `Tests/LocalizationTests.swift` when introducing another dynamic message shape.
5. Run `python3 Tests/check-localization.py` and `./Tests/release.sh` from `macos`. The build and release tests check language coverage, duplicate keys, missing and extra placeholders, and common hard-coded labels. The static check cannot judge translation quality or all dynamically constructed strings. Check new views in all languages at their minimum width.

## Sparkle release notes

Update `Resources/<code>.lproj/ReleaseNotes.json` for every release and language. Use the marketing version in `version`, a localized `title` without the version, one plain-text string per change in `changes`, and a localized GitHub link label in `link`. Run `python3 Tests/update-notes.py`. Packaging adds the version and release URL, escapes the text and embeds one description per language before signing. Editing the GitHub release body later does not affect these descriptions.

## Adding a language

Create a new `Resources/<code>.lproj` with both translated tables. Register its code in the `AppLanguage` case list, add the native language name, and define its plural rules. Add regression tests for its dates, counts and diagnostics. The settings menu and both builds discover registered languages automatically. Keep English as the fallback.

Add the same code to `CFBundleLocalizations` in `Sources/Updater/Info.plist`. The updater runs in a separate process. macOS uses its supported languages to select Sparkle’s translations for the language passed by KotLetter. Check the install and relaunch buttons with the system set to a different language.

The UI test host uses Russian for existing accessibility scenarios. Pass `-KotLetterLanguage en` to launch an English fixture. Use temporary profiles only.
