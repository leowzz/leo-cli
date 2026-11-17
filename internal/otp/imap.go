package otp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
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

var ErrMissingCredentials = errors.New("mailbox email and application password are required")

// Open connects a configured provider for the lifetime of ctx.
func Open(ctx context.Context, provider, email, appPassword string, debug DebugLog) (Inbox, error) {
	switch provider {
	case "gmail":
		email = strings.TrimSpace(email)
		appPassword = strings.Join(strings.Fields(appPassword), "")
		if email == "" || appPassword == "" {
			return nil, ErrMissingCredentials
		}
		return openIMAP(ctx, "imap.gmail.com:993", email, appPassword, debug)
	default:
		return nil, fmt.Errorf("unsupported mail provider %q (available: gmail)", provider)
	}
}

type imapInbox struct {
	client *client.Client
	close  func()
	seen   map[uint32]struct{}
	debug  DebugLog
}

type imapReadConn struct{ net.Conn }

func (c imapReadConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	// The IMAP reader treats EOF as a normal exit. Closing the socket
	// locally to end or cancel the query can instead interrupt Read.
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
		return n, io.EOF
	}
	return n, err
}

func openIMAP(ctx context.Context, address, email, password string, debug DebugLog) (*imapInbox, error) {
	debug.Printf("connecting to %s over TLS", address)
	dialer := &tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("connect to mail server: %w", err)
	}
	return startIMAP(ctx, conn, email, password, debug)
}

func startIMAP(ctx context.Context, conn net.Conn, email, password string, debug DebugLog) (*imapInbox, error) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeConn := func() {
		stop()
		_ = conn.Close()
	}
	debug.Printf("connected; starting IMAP session")
	c, err := client.New(imapReadConn{conn})
	if err != nil {
		closeConn()
		return nil, fmt.Errorf("start IMAP session: %w", err)
	}
	debug.Printf("authenticating with application password")
	if err := c.Login(email, password); err != nil {
		closeConn()
		return nil, fmt.Errorf("mail login failed; check the account email and application password")
	}
	debug.Printf("authenticated; opening INBOX read-only")
	if _, err := c.Select("INBOX", true); err != nil {
		closeConn()
		return nil, fmt.Errorf("open inbox: %w", err)
	}
	debug.Printf("inbox ready")
	return &imapInbox{client: c, close: closeConn, seen: make(map[uint32]struct{}), debug: debug}, nil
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
	unseen := 0
	for _, uid := range uids {
		if _, done := in.seen[uid]; !done {
			candidates.AddNum(uid)
			unseen++
		}
	}
	in.debug.Printf("IMAP search: candidates=%d already_checked=%d to_check=%d", len(uids), len(uids)-unseen, unseen)
	if candidates.Empty() {
		return nil
	}

	var recent imap.SeqSet
	received := make(map[uint32]time.Time)
	dated, undated := 0, 0
	var latest time.Time
	if err := in.fetch(&candidates, []imap.FetchItem{imap.FetchUid, imap.FetchInternalDate}, func(msg *imap.Message) {
		in.seen[msg.Uid] = struct{}{}
		if msg.InternalDate.IsZero() {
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
