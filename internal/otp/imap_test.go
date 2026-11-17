package otp

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIMAPReadsOnlyRecentMailOnceAcrossPolls(t *testing.T) {
	const mail = "From: Example <otp@example.com>\r\n\r\nCode: 001234\r\n"
	search := `UID SEARCH CHARSET UTF-8 SINCE "16-Nov-2026"`
	exchanges := []struct{ command, response string }{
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
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()
	serverDone := make(chan error, 1)
	go func() {
		err := func() error {
			if _, err := io.WriteString(serverConn, "* OK [CAPABILITY IMAP4rev1] ready\r\n"); err != nil {
				return err
			}
			r := bufio.NewReader(serverConn)
			for _, exchange := range exchanges {
				line, err := r.ReadString('\n')
				if err != nil {
					return err
				}
				tag, command, _ := strings.Cut(strings.TrimSpace(line), " ")
				if command != exchange.command && !(exchange.command == "LOGIN" && strings.HasPrefix(command, "LOGIN ")) {
					return fmt.Errorf("got %q, want %q", command, exchange.command)
				}
				untagged, reply, ok := strings.Cut(exchange.response, "|")
				if !ok {
					untagged, reply = "", untagged
				}
				if _, err := fmt.Fprintf(serverConn, "%s%s %s\r\n", untagged, tag, reply); err != nil {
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
