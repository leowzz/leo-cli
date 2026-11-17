package otp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// Inbox visits recently delivered messages once per session, without changing read status.
type Inbox interface {
	Recent(since time.Time, visit func(received time.Time, raw io.Reader)) error
	Close()
}

// DebugLog reports stages and counts without logging credentials or message data.
type DebugLog func(format string, args ...any)

func (log DebugLog) Printf(format string, args ...any) {
	if log != nil {
		log(format, args...)
	}
}

var (
	ErrMissingCredentials  = errors.New("mailbox email and application password are required")
	errMailLogin           = errors.New("mail login failed; check the account email and application password")
	errUnsupportedProvider = errors.New("unsupported mail provider")
)

// Open connects a configured provider for the lifetime of ctx.
func Open(ctx context.Context, provider, email, appPassword string, debug DebugLog) (Inbox, error) {
	in, err := openProvider(ctx, provider, email, appPassword, debug)
	if err != nil {
		return nil, err
	}
	return in, nil
}

func openProvider(ctx context.Context, provider, email, appPassword string, debug DebugLog) (*imapInbox, error) {
	switch provider {
	case "gmail":
		email = strings.TrimSpace(email)
		appPassword = strings.Join(strings.Fields(appPassword), "")
		if email == "" || appPassword == "" {
			return nil, ErrMissingCredentials
		}
		return openIMAP(ctx, "imap.gmail.com:993", email, appPassword, debug)
	default:
		return nil, fmt.Errorf("%w %q (available: gmail)", errUnsupportedProvider, provider)
	}
}

type imapInbox struct {
	client   *client.Client
	conn     net.Conn
	close    func()
	seen     map[uint32]struct{}
	validity uint32
	debug    DebugLog
}

type imapReadConn struct{ net.Conn }

func (c imapReadConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	// The IMAP reader treats EOF as a normal exit. Closing the socket
	// locally to end or cancel the query can instead interrupt Read.
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrDeadlineExceeded) {
		return n, io.EOF
	}
	return n, err
}

const imapTimeout = 15 * time.Second

func openIMAP(ctx context.Context, address, email, password string, debug DebugLog) (*imapInbox, error) {
	debug.Printf("connecting to %s over TLS", address)
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: imapTimeout},
		Config:    &tls.Config{MinVersion: tls.VersionTLS12},
	}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("connect to mail server: %w", err)
	}
	return startIMAP(ctx, conn, email, password, debug)
}

func startIMAP(ctx context.Context, conn net.Conn, email, password string, debug DebugLog) (*imapInbox, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	greetingTimeout := time.AfterFunc(imapTimeout, func() { _ = conn.Close() })
	closeConn := func() {
		stop()
		_ = conn.Close()
	}
	debug.Printf("connected; starting IMAP session")
	c, err := client.New(imapReadConn{conn})
	greetingTimeout.Stop()
	if err != nil {
		closeConn()
		return nil, fmt.Errorf("start IMAP session: %w", err)
	}
	c.Timeout = imapTimeout
	debug.Printf("authenticating with application password")
	if err := c.Login(email, password); err != nil {
		defer closeConn()
		select {
		case <-c.LoggedOut():
			return nil, fmt.Errorf("mail connection closed during login")
		default:
			var netErr net.Error
			if errors.As(err, &netErr) || errors.Is(err, net.ErrClosed) {
				return nil, fmt.Errorf("mail connection failed during login")
			}
			return nil, errMailLogin
		}
	}
	debug.Printf("authenticated; opening INBOX read-only")
	mailbox, err := c.Select("INBOX", true)
	if err != nil {
		closeConn()
		return nil, fmt.Errorf("open inbox: %w", err)
	}
	debug.Printf("inbox ready")
	return &imapInbox{client: c, conn: conn, close: closeConn, seen: make(map[uint32]struct{}), validity: mailbox.UidValidity, debug: debug}, nil
}

func (in *imapInbox) Close() { in.close() }

func (in *imapInbox) Recent(since time.Time, visit func(time.Time, io.Reader)) error {
	// IMAP SINCE compares calendar dates, ignoring time and timezone. Include
	// the earliest date the cutoff could fall on, then check INTERNALDATE.
	uids, err := in.client.UidSearch(&imap.SearchCriteria{Since: since.UTC().Add(-12 * time.Hour)})
	if err != nil {
		return fmt.Errorf("search inbox: %w", err)
	}
	var candidates imap.SeqSet
	// Drop UIDs that have left the search range, keeping memory bounded during watch.
	seen := make(map[uint32]struct{}, len(in.seen))
	for _, uid := range uids {
		if _, done := in.seen[uid]; done {
			seen[uid] = struct{}{}
		} else {
			candidates.AddNum(uid)
		}
	}
	in.seen = seen
	in.debug.Printf("IMAP search: candidates=%d already_checked=%d to_check=%d", len(uids), len(seen), len(uids)-len(seen))
	if candidates.Empty() {
		return nil
	}

	var recent imap.SeqSet
	received := make(map[uint32]time.Time)
	dated, undated := 0, 0
	var latest time.Time
	if err := in.fetch(&candidates, []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate}, func(msg *imap.Message) {
		if msg.InternalDate.IsZero() {
			in.seen[msg.Uid] = struct{}{}
			undated++
			return
		}
		dated++
		if msg.InternalDate.After(latest) {
			latest = msg.InternalDate
		}
		if !msg.InternalDate.Before(since) {
			recent.AddNum(msg.Uid)
			received[msg.Uid] = msg.InternalDate
		} else {
			in.seen[msg.Uid] = struct{}{}
		}
	}); err != nil {
		return fmt.Errorf("read message dates: %w", err)
	}
	if in.debug != nil {
		latestReceived := "none"
		if !latest.IsZero() {
			latestReceived = latest.Local().Format(time.RFC3339)
		}
		in.debug.Printf("delivery times: checked=%d outside_window=%d within_window=%d missing_date=%d latest_received=%s",
			dated+undated, dated-len(received), len(received), undated, latestReceived)
	}
	if recent.Empty() {
		return nil
	}

	section := &imap.BodySectionName{Peek: true}
	if err := in.fetch(&recent, []imap.FetchItem{imap.FetchUid, section.FetchItem()}, func(msg *imap.Message) {
		if body := msg.GetBody(section); body != nil {
			in.seen[msg.Uid] = struct{}{}
			visit(received[msg.Uid], body)
		}
	}); err != nil {
		return fmt.Errorf("read inbox messages: %w", err)
	}
	return nil
}

func (in *imapInbox) fetch(set *imap.SeqSet, items []imap.FetchItem, visit func(*imap.Message)) error {
	msgs := make(chan *imap.Message)
	done := make(chan error, 1)
	go func() { done <- in.client.UidFetch(set, items, msgs) }()
	for msg := range msgs {
		visit(msg)
	}
	return <-done
}
