// kotletter-transfer runs for a single user-initiated Mac export.
// Its parent owns stdin. EOF cancels listening, approval or transmission.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync/atomic"

	"kotletter/transfer"
)

type event struct {
	Event string `json:"event"`
	Value string `json:"value,omitempty"`
}

func run(in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := bufio.NewReaderSize(in, transfer.MaxPayload+2)
	start, err := r.ReadSlice('\n')
	if err != nil || string(start) != "start\n" {
		return errors.New("invalid")
	}
	enc := json.NewEncoder(out)
	approved := make(chan []byte, 1)
	var confirming, requesting atomic.Bool
	go func() {
		defer cancel()
		line, err := r.ReadSlice('\n')
		if err != nil || !confirming.Load() {
			return
		}
		approved <- append([]byte(nil), line[:len(line)-1]...)
		// The next bytes must be a bounded binary frame after a request,
		// or EOF when the parent cancels the session.
		if _, err := r.Peek(1); err != nil || !requesting.Load() {
			return
		}
		packet, err := transfer.ReadPasswordFrame(r)
		if err != nil {
			return
		}
		select {
		case approved <- packet:
		case <-ctx.Done():
			clear(packet)
			return
		}
		r.ReadByte()
	}()
	return transfer.Serve(ctx, fixture, func(kind, value string) error {
		if kind == "code" {
			confirming.Store(true)
		}
		if kind == "request" {
			requesting.Store(true)
		}
		return enc.Encode(event{kind, value})
	}, approved)
}

func main() {
	result := event{Event: "done"}
	if err := run(os.Stdin, os.Stdout); err != nil {
		result = event{"error", err.Error()}
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
