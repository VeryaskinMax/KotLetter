#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
Tests/ui-build.sh
open .build/KotLetterUITests.app
osascript -l JavaScript Tests/ui.js
osascript -e 'tell application id "ru.kotletter.ui-tests" to quit'
