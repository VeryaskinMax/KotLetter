package mailcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http/httptrace"
	"net/smtp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
	"github.com/emersion/go-sasl"
)

const timeout = 35 * time.Second
const connectionError = notice("Не удалось установить защищённое соединение. Проверьте сервер, порт, режим TLS и сертификат.")
const loginError = notice("Сервер отклонил аутентификацию. Проверьте логин, пароль приложения и доступность парольного входа.")

const interruptedLogin = notice("Соединение с почтовым сервером прервалось при подключении или входе.")
const missingLogin = notice("Укажите логин и пароль приложения в настройках профиля.")

func connectionFailure(err error) error {
	var certificateError *tls.CertificateVerificationError
	if errors.As(err, &certificateError) {
		return connectionError
	}
	if transient(err) {
		return interruptedLogin
	}
	return connectionError
}

// The worker owns both the delay and the socket. Stopping this profile or quitting
// the application cancels both. Interactive credential checks still make one attempt.
func syncLogin(login func() (*mailbox, error), report func(progress), wait func(time.Duration)) (*mailbox, error) {
	for attempt := 0; ; attempt++ {
		c, err := login()
		if err == nil {
			return c, nil
		}
		var reason string
		switch {
		case errors.Is(err, loginError) && attempt == 0:
			reason = "Сервер отклонил вход."
		case errors.Is(err, interruptedLogin) && attempt < 2:
			reason = "Соединение прервано."
		default:
			return nil, err
		}
		seconds := 5
		if attempt > 0 {
			seconds = 20
		}
		d := detailFor(err)
		d.Attempt = attempt + 1
		report(progress{Diagnostic: &d, Status: fmt.Sprintf("%s Повтор через %d с…", reason, seconds)})
		wait(time.Duration(seconds) * time.Second)
	}
}

// A TLS read returns EOF both for close_notify and for a bare TCP EOF on
// a record boundary. Observe the underlying socket without retaining bytes.
type idleSocket struct {
	net.Conn
	sawEOF atomic.Bool
}

func (s *idleSocket) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	if errors.Is(err, io.EOF) {
		s.sawEOF.Store(true)
	}
	return n, err
}

func syncGmail(r request) bool {
	return r.Action == "sync" && r.Endpoint.Security == "TLS" && gmailIMAP(r.Endpoint.Host)
}

// Restrict short deadlines to automatic Gmail checks. Never shorten body
// transfers, mailbox mutations, SMTP or an interactive connection check.
func pollTimeout(r request) time.Duration {
	if r.BackgroundPoll && syncGmail(r) {
		return 12 * time.Second
	}
	return timeout
}

func gmailIMAP(host string) bool {
	switch strings.TrimSuffix(strings.ToLower(host), ".") {
	case "imap.gmail.com", "imap.googlemail.com":
		return true
	}
	return false
}

// Share one initial deadline across DNS/TCP, direct TLS and the IMAP greeting.
// Authentication and downloads retain their own normal command deadlines.
func connectBudget(r request) time.Duration {
	if (syncGmail(r) && r.loginAttempt < 3) || (r.Action == "purge" && r.loginAttempt == 1) {
		return 12 * time.Second
	}
	return timeout
}

// net.Dialer surfaces DNS completion through the standard trace hooks.
// Keep the system resolver, address ordering and IPv4/IPv6 fallback intact.
func dialServer(ctx context.Context, address string, budget time.Duration, timings *syncTimings) (net.Conn, error) {
	dialer := net.Dialer{Timeout: budget}
	if timings == nil {
		return dialer.DialContext(ctx, "tcp", address)
	}
	start := time.Now()
	var dnsNanos atomic.Int64
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		DNSDone: func(httptrace.DNSDoneInfo) { dnsNanos.Store(time.Since(start).Nanoseconds()) },
	})
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if elapsed := dnsNanos.Load(); elapsed > 0 {
		timings.addDuration("DNS", "", time.Duration(elapsed))
	}
	timings.add("DIAL", "", start)
	return conn, err
}

func connect(r request, roots *x509.CertPool) (net.Conn, *tls.Config, error) {
	e := r.Endpoint
	if e.Host == "" || strings.ContainsAny(e.Host, "/@?#\\ \r\n") || e.Port < 1 || e.Port > 65535 || (e.Security != "TLS" && e.Security != "STARTTLS") {
		return nil, nil, atStage(connectionError, "connect", "CONNECT", "", nil)
	}
	cfg := &tls.Config{ServerName: e.Host, RootCAs: roots, MinVersion: tls.VersionTLS12}
	started := time.Now()
	budget := connectBudget(r)
	conn, err := dialServer(r.context(), net.JoinHostPort(e.Host, strconv.Itoa(e.Port)), budget, r.timings)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return nil, nil, loginFailure(connectionFailure(err), err, "connect", "DNS")
		}
		return nil, nil, loginFailure(connectionFailure(err), err, "connect", "DIAL")
	}
	if tcp, ok := conn.(*net.TCPConn); ok && probeIdleSocket(r) {
		// Best effort. The IMAP renewal deadline remains the last resort.
		_ = tcp.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 3})
	}
	if r.ctx != nil {
		// Execute owns this context and cancels it on return. Each reconnect
		// has its own socket. Never close another profile's connection.
		raw := conn
		context.AfterFunc(r.ctx, func() { raw.Close() })
	}
	deadline := time.Now().Add(timeout)
	if syncGmail(r) {
		deadline = started.Add(budget)
	}
	conn.SetDeadline(deadline)
	if e.Security == "TLS" {
		if r.Action == "watchInbox" {
			conn = &idleSocket{Conn: conn}
		}
		secure := tls.Client(conn, cfg)
		started = time.Now()
		err = secure.Handshake()
		r.timings.add("TLS", "", started)
		if err != nil {
			conn.Close()
			return nil, nil, loginFailure(connectionFailure(err), err, "connect", "TLS")
		}
		conn = secure
	}
	return conn, cfg, nil
}

// A FETCH can legitimately take longer than one command timeout. Extend its
// read deadline while bytes arrive, but still stop a stalled connection.
type fetchConn struct {
	net.Conn
	greetingDeadline time.Time
	active           atomic.Bool
	idle             time.Duration
	failure          atomic.Pointer[string]
}

func (c *fetchConn) SetDeadline(t time.Time) error {
	// client.New may issue CAPABILITY before its Timeout field is accessible.
	if !c.greetingDeadline.IsZero() && (t.IsZero() || t.After(c.greetingDeadline)) {
		t = c.greetingDeadline
	}
	return c.Conn.SetDeadline(t)
}

func (c *fetchConn) recordFailure(err error) {
	if err != nil {
		category := transportFailure(err)
		c.failure.CompareAndSwap(nil, &category)
	}
}

func (c *fetchConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.recordFailure(err)
	if n > 0 && c.active.Load() {
		c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	}
	return n, err
}

func (c *fetchConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.recordFailure(err)
	return n, err
}

type mailbox struct {
	watchFlags bool
	gmail      *gmailPass
	*client.Client
	pollLimit       time.Duration
	preferFetch     bool
	timings         *syncTimings
	compactFlags    bool
	wire            *fetchConn
	reconnect       func() (*mailbox, error)
	retriedSnapshot bool
}

// Scope the deadline to this read-only operation on this exact client.
// The sync may replace the underlying connection after an interruption.
func (c *mailbox) limitPoll() func() {
	client := c.Client
	old := client.Timeout
	if c.pollLimit > 0 && (old == 0 || old > c.pollLimit) {
		client.Timeout = c.pollLimit
	}
	return func() { client.Timeout = old }
}

func (c *mailbox) finishSync() {
	defer c.timings.add("LOGOUT", "", time.Now())
	// No outstanding writes remain. Do not hold the profile lock for 35 s
	// waiting for the server to close an already completed operation.
	c.Timeout = 2 * time.Second
	if err := c.Logout(); err != nil {
		c.Terminate()
	}
}

func imapLogin(r request) (*mailbox, error) { return imapLoginWithRoots(r, nil) }
func imapLoginWithRoots(r request, roots *x509.CertPool) (*mailbox, error) {
	started := time.Now()
	conn, cfg, err := connect(r, roots)
	if err != nil {
		return nil, err
	}
	wire := &fetchConn{Conn: conn, idle: timeout}
	if syncGmail(r) {
		wire.greetingDeadline = started.Add(connectBudget(r))
	}
	started = time.Now()
	c, err := client.New(wire)
	wire.greetingDeadline = time.Time{}
	r.timings.add("GREETING", "", started)
	if err != nil {
		conn.Close()
		return nil, loginFailure(connectionFailure(err), err, "connect", "GREETING")
	}
	// client.New already started the reader. Replacing ErrorLog here races
	// with a disconnect, whereas the client's own logger synchronizes writes.
	if logger, ok := c.ErrorLog.(*log.Logger); ok {
		logger.SetOutput(io.Discard)
	}
	c.Timeout = timeout
	if r.Endpoint.Security == "STARTTLS" {
		started = time.Now()
		err = c.StartTLS(cfg)
		r.timings.add("STARTTLS", "", started)
		if err != nil {
			conn.Close()
			return nil, loginFailure(connectionFailure(err), err, "connect", "STARTTLS")
		}
	}
	if r.Secret.Login == "" || r.Secret.Password == "" {
		conn.Close()
		return nil, atStage(missingLogin, "login", "", "", nil)
	}
	c.Timeout = pollTimeout(r)
	command := "AUTHENTICATE"
	started = time.Now()
	if r.Secret.Bearer {
		err = c.Authenticate(oauthIMAP{r.Secret})
	} else {
		support, probeErr := c.SupportAuth("PLAIN")
		r.timings.add("CAPABILITY", "", started)
		if probeErr != nil {
			conn.Close()
			return nil, loginFailure(connectionFailure(probeErr), probeErr, "login", "CAPABILITY")
		}
		started = time.Now()
		if support {
			err = c.Authenticate(sasl.NewPlainClient("", r.Secret.Login, r.Secret.Password))
		} else {
			command = "LOGIN"
			err = c.Login(r.Secret.Login, r.Secret.Password)
		}
	}
	r.timings.add(command, "", started)
	if err != nil {
		dropped := transient(err)
		conn.Close()
		if dropped {
			return nil, loginFailure(interruptedLogin, err, "login", command)
		}
		return nil, loginFailure(loginError, err, "login", command)
	}
	c.Timeout = timeout
	return &mailbox{Client: c, wire: wire, timings: r.timings, pollLimit: pollTimeout(r),
		preferFetch:  r.Action == "sync" && IsYandexIMAP(r.Endpoint.Host),
		compactFlags: r.Action == "sync" && (IsYandexIMAP(r.Endpoint.Host) || syncGmail(r))}, nil
}

type loginAuth struct {
	user, pass string
	step       int
}

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, connectionError
	}
	return "LOGIN", nil, nil
}
func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.pass), nil
	}
	return nil, loginError
}
func smtpLogin(r request) (*smtp.Client, error) { return smtpLoginWithRoots(r, nil) }
func smtpLoginWithRoots(r request, roots *x509.CertPool) (*smtp.Client, error) {
	conn, cfg, err := connect(r, roots)
	if err != nil {
		return nil, err
	}
	c, err := smtp.NewClient(conn, r.Endpoint.Host)
	if err != nil {
		conn.Close()
		return nil, connectionError
	}
	if r.Endpoint.Security == "STARTTLS" {
		if err = c.StartTLS(cfg); err != nil {
			c.Close()
			return nil, connectionError
		}
	}
	ok, mechs := c.Extension("AUTH")
	var auth smtp.Auth
	for _, m := range strings.Fields(strings.ToUpper(mechs)) {
		if r.Secret.Bearer {
			if m == "XOAUTH2" {
				auth = oauthSMTP{r.Secret}
				break
			}
			continue
		}
		if m == "PLAIN" {
			auth = smtp.PlainAuth("", r.Secret.Login, r.Secret.Password, r.Endpoint.Host)
			break
		}
		if m == "LOGIN" {
			auth = &loginAuth{user: r.Secret.Login, pass: r.Secret.Password}
		}
	}
	if !ok || auth == nil || r.Secret.Login == "" || r.Secret.Password == "" {
		c.Close()
		return nil, loginError
	}
	if err = c.Auth(auth); err != nil {
		c.Close()
		return nil, loginError
	}
	return c, nil
}
func (c *mailbox) folders() ([]folder, error) {
	defer c.limitPoll()()
	defer c.timings.add("LIST", "", time.Now())
	ch := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() { done <- c.List("", "*", ch) }()
	list := []folder{}
	for b := range ch {
		selectable := true
		for _, a := range b.Attributes {
			if strings.EqualFold(a, "\\Noselect") || strings.EqualFold(a, "\\NonExistent") {
				selectable = false
			}
		}
		list = append(list, folder{b.Name, suggest(b.Name, b.Delimiter, b.Attributes), b.Delimiter, selectable, selectable})
	}
	return list, atStage(<-done, "folders", "LIST", "", nil)
}

func (c *mailbox) messageCount(name string) (int, error) {
	defer c.timings.add("STATUS", name, time.Now())
	b, e := c.Status(name, []imap.StatusItem{imap.StatusMessages})
	if e != nil {
		return 0, atStage(e, "folders", "STATUS", name, nil)
	}
	if b == nil {
		return 0, atStage(io.ErrUnexpectedEOF, "folders", "STATUS", name, nil)
	}
	if _, reported := b.Items[imap.StatusMessages]; !reported {
		return 0, atStage(errors.New("missing STATUS MESSAGES"), "folders", "STATUS", name, nil)
	}
	return int(b.Messages), nil
}

// Counted distinguishes a real zero from a rejected STATUS. Always report the
// remote name: several server folders may share one local destination.
func reportFolderCounts(ctx context.Context, list []folder, count func(string) (int, error), report func(progress)) {
	for _, f := range list {
		if ctx.Err() != nil {
			return
		}
		if !f.Selectable {
			continue
		}
		n, err := count(f.Remote)
		report(progress{Folder: f.Remote, Total: n, Counted: err == nil})
	}
}

type snapshot struct {
	fromCatalog     bool // no IMAP mailbox was selected for this snapshot
	reused          bool
	valid, next     uint32
	ids             []uint32
	unread, flagged map[uint32]bool
}

func (c *mailbox) snapshot(name string) (snapshot, error) {
	return c.snapshotUsing(name, checkpoint{}, nil, false)
}
func (c *mailbox) snapshotUsing(name string, hint checkpoint, cached []uint32, allRead bool) (snapshot, error) {
	started := time.Now()
	b, err := c.Select(name, true)
	c.timings.add("EXAMINE", name, started)
	if err != nil {
		return snapshot{}, c.sessionError(atStage(err, "snapshot", "EXAMINE", name, nil), "command", started)
	}
	s := snapshot{valid: b.UidValidity, next: b.UidNext, unread: map[uint32]bool{}}
	if s.valid == 0 {
		return s, diagnosticError{notice("Сервер не предоставил UIDVALIDITY. Повторите проверку папок."), syncDiagnostic{Stage: "snapshot", Command: "EXAMINE", Reason: "invalid_response", Folder: folderCategory(name), Attempt: 1}}
	}
	if cached != nil && s.valid == hint.Valid && s.next == hint.Next {
		s.ids, s.reused = cached, true
	} else {
		s.ids, err = c.snapshotSearch(name, "UID_SEARCH_ALL", imap.NewSearchCriteria())
		if err != nil {
			return s, err
		}
	}
	if c.compactFlags && len(s.ids) == 0 {
		s.flagged = map[uint32]bool{}
		return s, nil
	}
	if !(s.reused && allRead) || (c.preferFetch && c.compactFlags && len(s.ids) <= 256) {
		// A bounded FETCH reads both flags in one round trip. Never infer
		// anything from missing rows (e.g. an EXPUNGE after the SEARCH).
		if c.compactFlags && len(s.ids) <= 256 {
			ok, err := c.snapshotFlags(name, &s)
			if err != nil || ok {
				return s, err
			}
		}
		criteria := imap.NewSearchCriteria()
		criteria.WithoutFlags = []string{imap.SeenFlag}
		ids, err := c.snapshotSearch(name, "UID_SEARCH_UNSEEN", criteria)
		if err != nil {
			return s, err
		}
		for _, id := range ids {
			s.unread[id] = true
		}
	}
	criteria := imap.NewSearchCriteria()
	criteria.WithFlags = []string{imap.FlaggedFlag}
	ids, err := c.snapshotSearch(name, "UID_SEARCH_FLAGGED", criteria)
	s.flagged = make(map[uint32]bool, len(ids))
	for _, uid := range ids {
		s.flagged[uid] = true
	}
	return s, err
}

func (c *mailbox) snapshotFlags(name string, snap *snapshot) (bool, error) {
	started := time.Now()
	set := new(imap.SeqSet)
	set.AddNum(snap.ids...)
	ch := make(chan *imap.Message, 16)
	done := make(chan error, 1)
	go func() { done <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchFlags}, ch) }()
	got := make(map[uint32]bool, len(snap.ids))
	unread, flagged := map[uint32]bool{}, map[uint32]bool{}
	complete := true
	for msg := range ch {
		if _, ok := msg.Items[imap.FetchFlags]; !ok || got[msg.Uid] || !set.Contains(msg.Uid) {
			complete = false
			continue
		}
		got[msg.Uid] = true
		unread[msg.Uid] = true
		for _, flag := range msg.Flags {
			switch {
			case strings.EqualFold(flag, imap.SeenFlag):
				delete(unread, msg.Uid)
			case strings.EqualFold(flag, imap.FlaggedFlag):
				flagged[msg.Uid] = true
			}
		}
	}
	err := <-done
	c.timings.add("UID_FETCH_FLAGS", name, started)
	if err != nil {
		if transient(err) || c.State() != imap.SelectedState {
			return false, c.sessionError(atStage(err, "snapshot", "UID_FETCH_FLAGS", name, nil), "command", started)
		}
		// Unsupported command. Keep the SEARCH path for the rest of the session.
		c.compactFlags = false
		return false, nil
	}
	if !complete || len(got) != len(snap.ids) {
		return false, nil
	}
	snap.unread, snap.flagged = unread, flagged
	return true, nil
}

// As in go-imap UidSearch, retry BADCHARSET once with US-ASCII. Execute
// exposes the tagged NO/BAD and response code that UidSearch drops.
func (c *mailbox) snapshotSearch(name, command string, criteria *imap.SearchCriteria) ([]uint32, error) {
	for charset := "UTF-8"; ; charset = "US-ASCII" {
		started := time.Now()
		if c.State() != imap.SelectedState {
			return nil, c.sessionError(atStage(client.ErrNoMailboxSelected, "snapshot", command, name, nil), "before", started)
		}
		var result responses.Search
		status, err := c.Execute(&commands.Uid{Cmd: &commands.Search{Charset: charset, Criteria: criteria}}, &result)
		c.timings.add(command, name, started)
		if status != nil && status.Code == imap.CodeBadCharset && charset == "UTF-8" {
			continue
		}
		if err == nil {
			err = status.Err()
		}
		return result.Ids, c.sessionError(atStage(err, "snapshot", command, name, status), "command", started)
	}
}

func (c *mailbox) dates(ids []uint32) (map[uint32]int64, error) {
	defer c.limitPoll()()
	dates := make(map[uint32]int64, len(ids))
	// Limit command length for sparse UID sets far into a mailbox.
	for len(ids) > 0 {
		n := min(500, len(ids))
		set := new(imap.SeqSet)
		set.AddNum(ids[:n]...)
		ch := make(chan *imap.Message, 16)
		done := make(chan error, 1)
		go func() { done <- c.UidFetch(set, []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate}, ch) }()
		for m := range ch {
			dates[m.Uid] = m.InternalDate.Unix()
		}
		if err := <-done; err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return dates, nil
}
func (c *mailbox) fetch(id uint32) (io.Reader, int64, error) {
	bodies, err := c.fetchBodies([]uint32{id})
	m := bodies[id]
	return m.body, m.stamp, err
}
func (c *mailbox) fetchBodies(ids []uint32) (map[uint32]fetchedMessage, error) {
	// The single extra byte distinguishes exactly-at-limit mail from a partial body.
	limit := automaticBytes
	if len(ids) > 1 {
		limit = importBatchBytes
	}
	return c.fetchWindow(ids, 0, limit+1)
}

func (c *mailbox) fetchWindow(ids []uint32, offset, size int) (map[uint32]fetchedMessage, error) {
	if c.State() != imap.SelectedState {
		return nil, client.ErrNoMailboxSelected
	}
	start := time.Now()
	var name string
	if box := c.Mailbox(); box != nil {
		name = box.Name
		defer c.timings.add("UID_FETCH", name, start)
	}
	if c.wire != nil {
		c.wire.active.Store(true)
		defer c.wire.active.Store(false)
	}
	set := new(imap.SeqSet)
	set.AddNum(ids...)
	section := &imap.BodySectionName{Peek: true, Partial: []int{offset, size}}
	ch := make(chan *imap.Message, 4)
	done := make(chan error, 1)
	// UidFetch discards the tagged status. Only a completed NO on a live
	// selected session can be isolated from the rest of the download.
	go func() {
		defer close(ch)
		cmd := &commands.Fetch{SeqSet: set, Items: []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate, section.FetchItem()}}
		status, err := c.Execute(&commands.Uid{Cmd: cmd}, &responses.Fetch{Messages: ch, SeqSet: set, Uid: true})
		if err == nil {
			err = status.Err()
		}
		done <- c.sessionError(atStage(err, "fetch", "UID_FETCH", name, status), "command", start)
	}()
	bodies := make(map[uint32]fetchedMessage, len(ids))
	for m := range ch {
		body := m.GetBody(section)
		// Some IMAP servers respond with BODY[] for a complete first range.
		if body == nil && offset == 0 {
			body = m.GetBody(&imap.BodySectionName{Peek: true})
		}
		if body == nil || m.Uid == 0 || !set.Contains(m.Uid) {
			continue
		}
		if len(ids) > 1 && body.Len() >= size {
			continue
		} // retry as a single message
		bodies[m.Uid] = fetchedMessage{body, m.InternalDate.Unix()}
	}
	err := <-done
	if err != nil {
		select {
		case <-c.LoggedOut():
			return nil, io.ErrUnexpectedEOF
		default:
		}
	}
	return bodies, err
}
func (c *mailbox) resumeFetch(name string, valid uint32) error {
	if c.reconnect == nil {
		return notice("Повторите синхронизацию папки.")
	}
	c.Terminate()
	fresh, err := c.reconnect()
	if err != nil {
		return err
	}
	c.Client, c.wire = fresh.Client, fresh.wire
	box, err := c.Select(name, true)
	if err != nil {
		return atStage(err, "fetch", "EXAMINE", name, nil)
	}
	if box.UidValidity != valid {
		return diagnosticError{notice("Сервер обновил папку. Повторите синхронизацию."),
			syncDiagnostic{Stage: "fetch", Command: "EXAMINE", Folder: folderCategory(name), Reason: "invalid_response", Attempt: 1}}
	}
	return nil
}

func (c *mailbox) move(src string, valid, id uint32, dest string) error {
	return c.moveUIDs(src, valid, []uint32{id}, dest)
}
func (c *mailbox) moveUIDs(src string, valid uint32, ids []uint32, dest string) error {
	ok, err := c.Support("MOVE")
	if err != nil {
		return err
	}
	if !ok {
		return notice("Сервер не поддерживает безопасное перемещение IMAP MOVE. Письмо осталось в исходной папке.")
	}
	b, err := c.Select(src, false)
	if err != nil {
		return err
	}
	if b.UidValidity != valid {
		return notice("UIDVALIDITY изменился. Обновите почту.")
	}
	set := new(imap.SeqSet)
	if b.ReadOnly || len(ids) == 0 {
		return notice("Сервер открыл папку только для чтения.")
	}
	set.AddNum(ids...)
	return c.UidMove(set, dest)
}

func (c *mailbox) moveWithUID(src string, valid, id uint32, dest string) (uint32, uint32, error) {
	box, err := c.Select(src, false)
	if err != nil {
		return 0, 0, err
	}
	if box.ReadOnly || box.UidValidity != valid {
		return 0, 0, notice("Папка изменилась или доступна только для чтения.")
	}
	set := new(imap.SeqSet)
	set.AddNum(id)
	var targetValid, targetUID uint32
	capture := func(status *imap.StatusResp) {
		if status == nil || !strings.EqualFold(string(status.Code), "COPYUID") || len(status.Arguments) != 3 {
			return
		}
		dst, err1 := imap.ParseNumber(status.Arguments[0])
		from, err2 := imap.ParseNumber(status.Arguments[1])
		to, err3 := imap.ParseNumber(status.Arguments[2])
		if err1 == nil && err2 == nil && err3 == nil && from == id {
			targetValid = dst
			targetUID = to
		}
	}
	status, err := c.Execute(&commands.Uid{Cmd: &commands.Move{SeqSet: set, Mailbox: dest}}, responses.HandlerFunc(func(resp imap.Resp) error {
		if s, ok := resp.(*imap.StatusResp); ok && strings.EqualFold(string(s.Code), "COPYUID") {
			capture(s)
			return nil
		}
		return responses.ErrUnhandled
	}))
	if err != nil {
		return 0, 0, err
	}
	capture(status)
	return targetValid, targetUID, status.Err()
}
