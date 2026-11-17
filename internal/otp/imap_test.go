package otp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

type imapExchange struct{ command, response string }

func scriptedIMAP(t *testing.T, exchanges []imapExchange) (net.Conn, <-chan error) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})
	serverDone := make(chan error, 1)
	go func() {
		err := func() error {
			if _, err := io.WriteString(serverConn, "* OK [CAPABILITY IMAP4rev1] ready\r\n"); err != nil {
				return err
			}
			r := bufio.NewReader(serverConn)
			var idleTag string
			for _, exchange := range exchanges {
				line, err := r.ReadString('\n')
				if err != nil {
					return err
				}
				tag, command, _ := strings.Cut(strings.TrimSpace(line), " ")
				if tag == "DONE" && command == "" {
					tag, command = idleTag, "DONE"
				}
				if command != exchange.command && !(exchange.command == "LOGIN" && strings.HasPrefix(command, "LOGIN ")) {
					return fmt.Errorf("got %q, want %q", command, exchange.command)
				}
				if command == "IDLE" {
					idleTag = tag
				}
				untagged, reply, ok := strings.Cut(exchange.response, "|")
				if !ok {
					untagged, reply = "", untagged
				}
				if reply != "" {
					untagged += tag + " " + reply + "\r\n"
				}
				if _, err := io.WriteString(serverConn, untagged); err != nil {
					return err
				}
			}
			return nil
		}()
		serverDone <- err
		if err != nil {
			_ = serverConn.Close()
		}
	}()
	return clientConn, serverDone
}

func TestIMAPReadsOnlyRecentMailOnceAcrossPolls(t *testing.T) {
	const mail = "From: Example <otp@example.com>\r\n\r\nCode: 001234\r\n"
	search := `UID SEARCH CHARSET UTF-8 SINCE "16-Nov-2026"`
	exchanges := []imapExchange{
		{"LOGIN", "OK [CAPABILITY IMAP4rev1] logged in"},
		{"EXAMINE INBOX", "* 3 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n|OK [READ-ONLY] open"},
		{search, "* SEARCH 1 2 4\r\n|OK search"},
		{"UID FETCH 1:2,4 (UID INTERNALDATE)", "* 1 FETCH (UID 1 INTERNALDATE \"17-Nov-2026 00:04:59 +0000\")\r\n* 2 FETCH (UID 2 INTERNALDATE \"17-Nov-2026 00:05:00 +0000\")\r\n* 3 FETCH (UID 4 INTERNALDATE NIL)\r\n|OK dates"},
		{"UID FETCH 2 (UID BODY.PEEK[])", fmt.Sprintf("* 2 FETCH (UID 2 BODY[] {%d}\r\n%s)\r\n|OK body", len(mail), mail)},
		{search, "* 4 EXISTS\r\n* SEARCH 1 2 4 5\r\n|OK search"},
		{"UID FETCH 5 (UID INTERNALDATE)", "* 4 FETCH (UID 5 INTERNALDATE \"17-Nov-2026 00:06:00 +0000\")\r\n|OK dates"},
		{"UID FETCH 5 (UID BODY.PEEK[])", fmt.Sprintf("* 4 FETCH (UID 5 BODY[] {%d}\r\n%s)\r\n|OK body", len(mail), mail)},
		{search, "* SEARCH 1 2 4 5\r\n|OK search"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	clientConn, serverDone := scriptedIMAP(t, exchanges)

	var diagnostics strings.Builder
	inbox, err := startIMAP(ctx, clientConn, "otp@example.com", "fake-password", log.New(&diagnostics, "", 0).Printf)
	if err != nil {
		t.Fatal(err)
	}
	defer inbox.Close()
	cutoff := time.Date(2026, 11, 17, 0, 5, 0, 0, time.UTC)
	var received []time.Time
	for _, count := range []int{1, 2, 2} {
		if err := inbox.Recent(cutoff, func(at time.Time, raw io.Reader) {
			result, status := (Matcher{Keyword: "example", Digits: 6}).Match(at, raw)
			if status != MatchFound || result.Code != "001234" {
				t.Errorf("unexpected result: %#v, status %v", result, status)
			}
			received = append(received, at.UTC())
		}); err != nil {
			select {
			case serverErr := <-serverDone:
				if serverErr != nil {
					t.Fatal(serverErr)
				}
			default:
			}
			t.Fatal(err)
		}
		if len(received) != count {
			t.Fatalf("received %d messages, want %d", len(received), count)
		}
	}
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(received, []time.Time{cutoff, cutoff.Add(time.Minute)}) {
		t.Fatalf("unexpected delivery times: %v", received)
	}
	wantDates := "outside_window=1 within_window=1 missing_date=1 latest_received=" + cutoff.Local().Format(time.RFC3339)
	if !strings.Contains(diagnostics.String(), wantDates) {
		t.Fatalf("missing delivery time diagnostics: %s", diagnostics.String())
	}
	inbox.Close()
	select {
	case <-inbox.client.LoggedOut():
	case <-ctx.Done():
		t.Fatal("closing the inbox did not stop the IMAP reader")
	}
}

func TestIMAPWatchWakesAndReconnectsWithoutRepeatingMail(t *testing.T) {
	const search = `UID SEARCH CHARSET UTF-8 SINCE "16-Nov-2026"`
	mail := func(uid int) []imapExchange {
		raw := fmt.Sprintf("From: Example <otp@example.com>\r\n\r\nCode: %06d\r\n", uid)
		return []imapExchange{
			{fmt.Sprintf("UID FETCH %d (UID INTERNALDATE)", uid), fmt.Sprintf("* %d FETCH (UID %d INTERNALDATE \"17-Nov-2026 00:05:00 +0000\")\r\n|OK dates", uid, uid)},
			{fmt.Sprintf("UID FETCH %d (UID BODY.PEEK[])", uid), fmt.Sprintf("* %d FETCH (UID %d BODY[] {%d}\r\n%s)\r\n|OK body", uid, uid, len(raw), raw)},
		}
	}
	firstScript := []imapExchange{
		{"LOGIN", "OK [CAPABILITY IMAP4rev1 IDLE] logged in"},
		{"EXAMINE INBOX", "* 1 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n|OK [READ-ONLY] open"},
		{search, "* SEARCH 1\r\n|OK search"},
	}
	firstScript = append(firstScript, mail(1)...)
	firstScript = append(firstScript,
		imapExchange{"IDLE", "+ idling\r\n* 1 EXISTS\r\n* 2 EXISTS\r\n|"},
		imapExchange{"DONE", "OK idle complete"},
		imapExchange{search, "* SEARCH 1 2\r\n|OK search"},
	)
	firstScript = append(firstScript, mail(2)...)
	firstScript = append(firstScript, imapExchange{"IDLE", "+ idling\r\n* BYE session expired\r\n|"})

	secondScript := []imapExchange{
		{"LOGIN", "OK [CAPABILITY IMAP4rev1 IDLE] logged in"},
		{"EXAMINE INBOX", "* 3 EXISTS\r\n* OK [UIDVALIDITY 1] stable\r\n|OK [READ-ONLY] open"},
		{search, "* SEARCH 1 2 3\r\n|OK search"},
	}
	secondScript = append(secondScript, mail(3)...)
	secondScript = append(secondScript, imapExchange{"IDLE", "+ idling\r\n|"})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	first, firstDone := scriptedIMAP(t, firstScript)
	second, secondDone := scriptedIMAP(t, secondScript)
	connects := 0
	var delays []time.Duration
	w := &Watcher{ctx: ctx, connect: func() (*imapInbox, error) {
		connects++
		conn := first
		if connects == 2 {
			conn = second
		} else if connects > 2 {
			return nil, errors.New("unexpected reconnect")
		}
		return startIMAP(ctx, conn, "otp@example.com", "fake-password", nil)
	}, onRetry: func(d time.Duration) { delays = append(delays, d) }}
	defer w.Close()
	cutoff := time.Date(2026, 11, 17, 0, 5, 0, 0, time.UTC)
	var codes []string
	for _, want := range []string{"000001", "000002", "000003"} {
		err := w.Recent(cutoff, func(at time.Time, raw io.Reader) {
			result, _ := (Matcher{Keyword: "example", Digits: 6}).Match(at, raw)
			codes = append(codes, result.Code)
		})
		if err != nil || len(codes) == 0 || codes[len(codes)-1] != want {
			t.Fatalf("query for %s: codes = %v, error = %v", want, codes, err)
		}
		if want != "000003" {
			if err := w.Wait(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal(codes, []string{"000001", "000002", "000003"}) || connects != 2 || !slices.Equal(delays, []time.Duration{2 * time.Second}) {
		t.Fatalf("codes=%v sessions=%d retry delays=%v", codes, connects, delays)
	}
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	finalScript := make(chan error, 1)
	go func() {
		select {
		case err := <-secondDone:
			finalScript <- err
		case <-ctx.Done():
			finalScript <- ctx.Err()
		}
		cancel()
	}()
	if err := w.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceling idle watch: %v", err)
	}
	if err := <-finalScript; err != nil {
		t.Fatal(err)
	}
}
