//go:build transferfixture

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"kotletter/transfer"
)

func TestHelperPipes(t *testing.T) {
	for _, stage := range []string{"listening", "paired", "success"} {
		t.Run(stage, func(t *testing.T) {
			in, mac := io.Pipe()
			events, out := io.Pipe()
			defer in.Close()
			defer out.Close()
			defer events.Close()
			defer mac.Close()
			done := make(chan error, 1)
			go func() {
				defer out.Close()
				done <- run(in, out)
			}()
			next := func(kind string) string {
				t.Helper()
				var e event
				if err := json.NewDecoder(events).Decode(&e); err != nil || e.Event != kind || e.Value == "" {
					t.Fatal(kind, err)
				}
				return e.Value
			}
			if _, err := io.WriteString(mac, "start\n"); err != nil {
				t.Fatal(err)
			}
			qr := next("qr")
			if stage != "listening" {
				ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
				defer cancel()
				client, err := transfer.Dial(ctx, qr, "", true)
				if err != nil {
					t.Fatal(err)
				}
				if next("code") != client.Code {
					t.Fatal("wrong display code")
				}
				if stage == "success" {
					jsonData := []byte("{\"version\":1,\"profiles\":[],\"settings\":{\"theme\":\"dark\"}}")
					if _, err := mac.Write(append(jsonData, '\n')); err != nil {
						t.Fatal(err)
					}
					data, err := client.Receive()
					if err != nil || !bytes.Equal(jsonData, data) {
						t.Fatal("payload mismatch", err)
					}
				}
			}
			if stage != "success" {
				mac.Close()
			}
			select {
			case err := <-done:
				if (err == nil) != (stage == "success") {
					t.Fatal("unexpected termination", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("helper did not stop after EOF")
			}
		})
	}
}

func TestMalformedCommand(t *testing.T) {
	var out bytes.Buffer
	if err := run(strings.NewReader("unknown\n"), &out); err == nil || out.Len() != 0 {
		t.Fatal("wrong command must not start transfer")
	}
}
