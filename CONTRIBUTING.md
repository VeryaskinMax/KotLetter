# Contributing to KotLetter

Start with the [build guide](macos/README.md). Use a disposable account for manual tests. Keep all real mail, profile directories, local configuration, signing material, logs and screenshots out of contributions.

## Before committing

From the repository root, install the pinned version of Gitleaks and run its self-test. The installer checks the SHA-256 digest before extracting the executable into the local build directory.

```sh
./scripts/install-gitleaks.sh
python3 scripts/test-secrets.py
python3 scripts/check-secrets.py --staged
```

To run the check automatically on every local commit, first check for an existing hooks configuration. If this checkout does not use other hooks, run `git config --local core.hooksPath .githooks`. Otherwise integrate `python3 scripts/check-secrets.py --staged` in your existing pre-commit hook.

Run `python3 scripts/check-secrets.py --history` on a full checkout to check all available refs. For an unpacked clean release use `python3 scripts/check-secrets.py --dir /path/to/source`. The workflow runs on pushes and pull requests. It cannot prevent the initial upload of a secret. Review the staged diff, file names, commit message and Git author email before pushing. Use a GitHub no-reply address if you want your email to stay private.

## Before proposing a change

- Run `./macos/Tests/release.sh` and add regression tests for changed behavior.
- Follow the [localization guide](macos/LOCALIZATION.md). Update every supported language together.
- Use synthetic examples. Review assets and license notices when adding dependencies.
- Describe the change and include the steps you used to verify it.
