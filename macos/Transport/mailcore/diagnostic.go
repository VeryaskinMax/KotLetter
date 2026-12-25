package mailcore

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/emersion/go-imap"
	"github.com/mattn/go-sqlite3"
)

// The only data intended for persistent logging. Never put response text,
// message IDs, paths, mailbox names or account identifiers in this struct.
type syncDiagnostic struct {
	Stage     string `json:"stage"`
	Command   string `json:"command,omitempty"`
	Reason    string `json:"reason"`
	Folder    string `json:"folder,omitempty"`
	Attempt   int    `json:"attempt"`
	Status    string `json:"status,omitempty"`
	Code      string `json:"code,omitempty"`
	State     string `json:"state,omitempty"`
	Transport string `json:"transport,omitempty"`
	Closure   string `json:"closure,omitempty"`
	Phase     string `json:"phase,omitempty"`
	CommandMs int64  `json:"commandMs,omitempty"`
}

// go-imap returns a generic "connection closed" when its reader exits.
// Keep only the first I/O error category, never the bytes or error text.
func transportFailure(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, io.EOF):
		return "eof"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "truncated"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, syscall.EPIPE):
		return "broken_pipe"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	}
	return "other"
}

func (c *mailbox) sessionError(err error, phase string, start time.Time) error {
	if err == nil {
		return nil
	}
	d := detailFor(err)
	d.Phase = phase
	d.CommandMs = time.Since(start).Milliseconds()
	switch c.State() {
	case imap.SelectedState:
		d.State = "selected"
	case imap.AuthenticatedState:
		d.State = "authenticated"
	case imap.NotAuthenticatedState:
		d.State = "unauthenticated"
	case imap.LogoutState:
		// After login go-imap v1 enters LogoutState on an untagged BYE.
		d.State = "logout"
	}
	if c.wire != nil {
		if cause := c.wire.failure.Load(); cause != nil {
			d.Transport = *cause
			if secure, ok := c.wire.Conn.(*tls.Conn); ok && d.Transport == "eof" {
				if sock, ok := secure.NetConn().(*idleSocket); ok {
					d.Closure = "tlsNotify"
					if sock.sawEOF.Load() {
						d.Closure = "tcpEOF"
					}
				}
			}
		}
	}
	return diagnosticError{err, d}
}

type diagnosticError struct {
	error
	detail syncDiagnostic
}

func (e diagnosticError) Unwrap() error { return e.error }

func folderCategory(name string) string {
	if name == "" {
		return ""
	}
	switch suggest(name, "/", nil) {
	case systemFolders[0]:
		return "inbox"
	case systemFolders[1]:
		return "sent"
	case systemFolders[2]:
		return "drafts"
	case systemFolders[3]:
		return "spam"
	case systemFolders[4]:
		return "trash"
	default:
		return "custom"
	}
}

// Classified values are evidence for diagnostics only. Retry decisions still
// use the original error chain. A protocol code takes priority over prose.
func failureReason(err error, status *imap.StatusResp) string {
	if status != nil {
		switch status.Code {
		case "UNAVAILABLE":
			return "unavailable"
		case "LIMIT", "OVERQUOTA":
			return "limit"
		case "NOPERM", "AUTHORIZATIONFAILED":
			return "denied"
		case "AUTHENTICATIONFAILED":
			return "authentication"
		case "EXPIRED":
			return "session"
		}
	}
	var db sqlite3.Error
	var ne net.Error
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return "disk_full"
	case errors.As(err, &db):
		if db.Code == sqlite3.ErrFull {
			return "disk_full"
		}
		return "sqlite"
	case errors.As(err, &cert):
		return "tls"
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case errors.Is(err, interruptedLogin):
		return "disconnected"
	case errors.Is(err, connectionError):
		return "connection"
	case errors.Is(err, missingLogin):
		return "credentials"
	case errors.Is(err, loginError):
		return "authentication"
	case transient(err):
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return "connection"
		}
		return "disconnected"
	}
	// Some high-level go-imap calls return only the text of the final response.
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "too many connections"), strings.Contains(text, "rate limit"), strings.Contains(text, "too many requests"), strings.Contains(text, "connection limit"):
		return "limit"
	case strings.Contains(text, "temporarily unavailable"), strings.Contains(text, "try again later"), strings.Contains(text, "temporary failure"), strings.Contains(text, "temporarily disabled"):
		return "unavailable"
	case strings.Contains(text, "session expired"), strings.Contains(text, "session closed"), strings.Contains(text, "invalid session"), strings.Contains(text, "not authenticated"), strings.Contains(text, "no mailbox selected"):
		return "session"
	case strings.Contains(text, "permission denied"), strings.Contains(text, "access denied"), strings.Contains(text, "not permitted"):
		return "denied"
	case strings.Contains(text, "authentication failed"), strings.Contains(text, "invalid credentials"):
		return "authentication"
	case strings.Contains(text, "timed out"), strings.Contains(text, "timeout"):
		return "timeout"
	}
	if status != nil {
		switch status.Type {
		case imap.StatusRespNo:
			return "imap_no"
		case imap.StatusRespBad:
			return "imap_bad"
		}
	}
	return "unknown"
}

func detailFor(err error) syncDiagnostic {
	var tagged diagnosticError
	if errors.As(err, &tagged) {
		return tagged.detail
	}
	d := syncDiagnostic{Stage: "sync", Reason: failureReason(err, nil), Attempt: 1}
	if d.Reason == "sqlite" || d.Reason == "disk_full" {
		d.Stage = "storage"
	}
	return d
}

func atStage(err error, stage, command, folder string, status *imap.StatusResp) error {
	if err == nil {
		return nil
	}
	d := syncDiagnostic{Stage: stage, Command: command, Folder: folderCategory(folder), Reason: failureReason(err, status), Attempt: 1}
	// These are protocol tokens, not text matches. Never trust server-defined
	// extension codes or the free-form info that follows the status.
	if status != nil {
		switch status.Type {
		case imap.StatusRespNo, imap.StatusRespBad:
			d.Status = string(status.Type)
		}
		switch status.Code {
		case "UNAVAILABLE", "LIMIT", "OVERQUOTA", "NOPERM", "AUTHORIZATIONFAILED", "AUTHENTICATIONFAILED", "EXPIRED", imap.CodeBadCharset:
			d.Code = string(status.Code)
		}
	}
	return diagnosticError{err, d}
}

// Keep the existing public login error and retry policy, but classify the cause
// before it is replaced by a user-facing notice.
func loginFailure(public, cause error, stage, command string) error {
	d := detailFor(public)
	d.Stage, d.Command = stage, command
	if reason := failureReason(cause, nil); reason != "unknown" {
		d.Reason = reason
	}
	return diagnosticError{public, d}
}

func progressResponse(p progress) map[string]any {
	response := map[string]any{}
	if p.Diagnostic != nil {
		response["diagnostic"] = p.Diagnostic
	}
	if p.Diagnostic == nil || p.Status != "" || p.Purge != nil {
		response["progress"] = p
	}
	return response
}

func failureResponse(action string, err error) map[string]any {
	response := map[string]any{"error": safe(err)}
	if action == "sync" || action == "watchInbox" || action == "watchVisible" || action == "purge" {
		response["diagnostic"] = detailFor(err)
	}
	return response
}
