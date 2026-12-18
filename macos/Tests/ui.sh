#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
. Packaging/build-work.sh
start_build
. Tests/ui-app.sh
if pgrep -x KotLetterUITests >/dev/null; then
  echo "Quit the existing KotLetterUITests host before running the suite." >&2
  exit 1
fi
open "$app"
finish_test() {
  if pgrep -x KotLetterUITests >/dev/null; then
    osascript -e 'tell application id "ru.kotletter.ui-tests" to quit'
  fi
}
osascript -l JavaScript Tests/ui.js "$@"
