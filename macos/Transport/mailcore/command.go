// Package mailcore executes KotLetter mail commands in-process. The caller
// owns the input and output streams, credentials and private storage paths.
package mailcore

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"time"
)

// Command represents one request. Read a fresh command for each execution.
type Command struct {
	req   *request
	input io.Reader
}

// ReadCommand reads one JSON value without waiting for EOF. Malformed input
// produces the zero command, which writes the standard failure envelope.
func ReadCommand(input io.Reader) Command {
	var r request
	decoder := json.NewDecoder(input)
	if decoder.Decode(&r) != nil {
		return Command{}
	}
	if r.Action == "watchVisible" {
		r.wake = make(chan struct{}, 1)
		// Swift sends one line of JSON followed by one newline per hint.
		// Decode can already have read some or all of these bytes.
		input = io.MultiReader(decoder.Buffered(), input)
	}
	return Command{req: &r, input: input}
}

// AwaitEOF is for the desktop worker only. No second command is accepted.
// On a visible-page watch, forward coalesced wake-ups from the INBOX listener.
func (cmd Command) AwaitEOF() {
	if cmd.req.wake == nil {
		io.Copy(io.Discard, cmd.input)
		return
	}
	reader := bufio.NewReader(cmd.input)
	initial := true
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return
		}
		if b != '\n' {
			continue
		}
		if initial {
			initial = false
			continue
		}
		select {
		case cmd.req.wake <- struct{}{}:
		default:
		}
	}
}

// Interruptible reports whether a running command supports cancellation.
// In particular an SMTP submission must return its actual outcome.
func (cmd Command) Interruptible() bool {
	if cmd.req == nil {
		return false
	}
	switch cmd.req.Action {
	case "sync", "watchInbox", "watchVisible", "serverFolderCounts":
		return true
	}
	return false
}

// Execute writes newline-delimited JSON events followed by one result or
// public error. Cancellation and output failures are returned to the caller.
// The writer must consume progress promptly and must not log mail or secrets.
func (cmd Command) Execute(ctx context.Context, output io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	enc := json.NewEncoder(output)
	if cmd.req == nil {
		return enc.Encode(map[string]any{"error": "Неверный запрос."})
	}
	r := *cmd.req
	interruptible := cmd.Interruptible()
	if !interruptible {
		ctx = context.WithoutCancel(ctx)
	}
	// An embedded worker outlives the command. Release its sockets even
	// if a server failed to close them after LOGOUT or QUIT.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.ctx = ctx
	var writeErr error
	value, err := run(r, func(p progress) {
		if writeErr == nil && ctx.Err() == nil {
			writeErr = enc.Encode(progressResponse(p))
			if writeErr != nil && interruptible {
				cancel()
			}
		}
	})
	if writeErr != nil {
		return writeErr
	}
	if stopped := ctx.Err(); stopped != nil {
		return stopped
	}
	if err != nil {
		return enc.Encode(failureResponse(r.Action, err))
	}
	return enc.Encode(map[string]any{"result": value})
}

func (r *request) context() context.Context {
	if r.ctx == nil {
		return context.Background()
	}
	return r.ctx
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}
