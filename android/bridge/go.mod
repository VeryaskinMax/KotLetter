module kotletter/android/bridge

go 1.26.12

require (
	github.com/mattn/go-sqlite3 v1.14.55
	golang.org/x/net v0.65.0
	kotletter/transfer v0.0.0
	kotletter/transport v0.0.0
)

require (
	github.com/emersion/go-imap v1.2.1 // indirect
	github.com/emersion/go-message v0.18.2 // indirect
	github.com/emersion/go-sasl v0.0.0-20241020182733-b788ff22d5a6 // indirect
	golang.org/x/mobile v0.0.0-20261210021432-8278c22f72ca // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
)

replace kotletter/transport => ../../macos/Transport

replace kotletter/transfer => ../../macos/Transfer

tool (
	golang.org/x/mobile/cmd/gobind
	golang.org/x/mobile/cmd/gomobile
)
