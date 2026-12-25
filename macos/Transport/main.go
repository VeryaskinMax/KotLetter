// kotletter-mail runs a single mail command for the macOS Swift bridge.
package main

import (
	"context"
	"io"
	"log"
	"os"
	"syscall"

	"kotletter/transport/mailcore"
)

func main() {
	syscall.Umask(0077)
	log.SetOutput(io.Discard)
	cmd := mailcore.ReadCommand(os.Stdin)
	if cmd.Interruptible() {
		// Swift keeps the pipe open until the final response. If the app
		// disappears, stop this dedicated worker even during a blocked call.
		go func() {
			cmd.AwaitEOF()
			os.Exit(0)
		}()
	}
	if err := cmd.Execute(context.Background(), os.Stdout); err != nil {
		os.Exit(1)
	}
}
