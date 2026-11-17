package otp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/commands"
	"github.com/emersion/go-imap/responses"
)

const watchRefresh = time.Minute

// ErrWatchInterrupted means a watch query stopped early and Wait will reconnect.
var ErrWatchInterrupted = errors.New("mail connection interrupted")

// Watcher keeps the watch session and deduplication state across reconnects.
type Watcher struct {
	ctx        context.Context
	connect    func() (*imapInbox, error)
	onRetry    func(time.Duration)
	session    *imapInbox
	seen       map[uint32]struct{}
	validity   uint32
	retryDelay time.Duration
}

func NewWatcher(ctx context.Context, provider, email, password string, debug DebugLog, onRetry func(time.Duration)) *Watcher {
	return &Watcher{
		ctx: ctx,
		connect: func() (*imapInbox, error) {
			return openProvider(ctx, provider, email, password, debug)
		},
		onRetry: onRetry,
	}
}

func (w *Watcher) Recent(since time.Time, visit func(time.Time, io.Reader)) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.session == nil {
		in, err := w.connect()
		if err != nil {
			if errors.Is(err, ErrMissingCredentials) || errors.Is(err, errMailLogin) || errors.Is(err, errUnsupportedProvider) {
				return err
			}
			return ErrWatchInterrupted
		}
		if w.validity == in.validity && in.validity != 0 {
			in.seen = w.seen
		}
		w.session = in
	}
	if err := w.session.Recent(since, visit); err != nil {
		w.Close()
		return ErrWatchInterrupted
	}
	w.retryDelay = 0
	return nil
}

func (w *Watcher) Wait() error {
	if w.session != nil {
		if err := w.session.wait(w.ctx); err == nil {
			return nil
		}
		w.Close()
	}
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.retryDelay == 0 {
		w.retryDelay = 2 * time.Second
	} else {
		w.retryDelay = min(2*w.retryDelay, time.Minute)
	}
	if w.onRetry != nil {
		w.onRetry(w.retryDelay)
	}
	timer := time.NewTimer(w.retryDelay)
	defer timer.Stop()
	select {
	case <-w.ctx.Done():
		return w.ctx.Err()
	case <-timer.C:
		return w.ctx.Err()
	}
}

func (w *Watcher) Close() {
	if w.session != nil {
		w.validity, w.seen = w.session.validity, w.session.seen
		w.session.Close()
		w.session = nil
	}
}

func (in *imapInbox) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	supportsIdle, err := in.client.Support("IDLE")
	if err != nil {
		return err
	}
	if !supportsIdle {
		if err := in.conn.SetDeadline(time.Time{}); err != nil {
			return err
		}
		in.debug.Printf("server does not support IMAP IDLE; checking again in %s", watchRefresh)
		timer := time.NewTimer(watchRefresh)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-in.client.LoggedOut():
			return io.EOF
		case <-timer.C:
			return nil
		}
	}
	in.debug.Printf("waiting for IMAP new-mail notifications (refresh in %s)", watchRefresh)
	stop := make(chan struct{})
	finish := sync.OnceFunc(func() { close(stop) })
	defer finish()
	timer := time.AfterFunc(watchRefresh, finish)
	defer timer.Stop()
	// Allow the notification wait plus a bounded time for the DONE exchange.
	in.client.Timeout = watchRefresh + imapTimeout
	defer func() { in.client.Timeout = imapTimeout }()
	handler := &idleForMail{
		Idle: responses.Idle{Stop: stop, RepliesCh: make(chan []byte, 1)},
		newMail: func(count uint32) {
			mailbox := in.client.Mailbox()
			if mailbox == nil || mailbox.Messages != count {
				finish()
			}
		},
	}
	status, err := in.client.Execute(&commands.Idle{}, handler)
	if err != nil {
		return fmt.Errorf("wait for inbox changes: %w", err)
	}
	return status.Err()
}

// Extend the library's IDLE response handler to wake on new-mail notifications.
// Leave all mailbox updates available to its normal unsolicited-response handler.
type idleForMail struct {
	responses.Idle
	newMail func(uint32)
}

func (r *idleForMail) Handle(resp imap.Resp) error {
	if data, ok := resp.(*imap.DataResp); ok {
		if name, fields, ok := imap.ParseNamedResp(data); ok && name == "EXISTS" && len(fields) == 1 {
			if count, err := imap.ParseNumber(fields[0]); err == nil {
				r.newMail(count)
			}
		}
	}
	return r.Idle.Handle(resp)
}
