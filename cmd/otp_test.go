package cmd

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leo/leo-cli/internal/otp"
)

type otpTestInbox struct {
	poll func(since time.Time, visit func(time.Time, io.Reader)) error
}

func (in otpTestInbox) Recent(since time.Time, visit func(time.Time, io.Reader)) error {
	return in.poll(since, visit)
}

func (otpTestInbox) Close() {}

func TestOTPWaitAppendsCodesInSendTimeOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	received := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)
	polls := 0
	inbox := otpTestInbox{poll: func(_ time.Time, visit func(time.Time, io.Reader)) error {
		polls++
		if polls == 1 {
			visit(received, strings.NewReader("Date: Tue, 17 Nov 2026 07:59:30 +0000\r\n\r\nLogin code: 000002"))
			visit(received, strings.NewReader("Date: Tue, 17 Nov 2026 07:59:00 +0000\r\n\r\nLogin code: 000001"))
			visit(received, strings.NewReader("Subject: Login\r\n\r\nPrivate text: 000004 and 000005"))
		} else {
			visit(received, strings.NewReader("Subject: Login\r\n\r\nCode: 00 00 03"))
			cancel()
		}
		return nil
	}}
	var out, diagnostics strings.Builder
	err := runOTP(ctx, inbox, otp.Matcher{Keyword: "login", Digits: 6}, 3*time.Minute, time.Millisecond, &out, log.New(&diagnostics, "", 0).Printf)
	if err != nil {
		t.Fatal(err)
	}
	want := received.Add(-time.Minute).Local().Format(time.DateTime) + "\t000001\n" +
		received.Add(-30*time.Second).Local().Format(time.DateTime) + "\t000002\n" +
		received.Local().Format(time.DateTime) + "\t000003\n"
	if polls != 2 || out.String() != want {
		t.Fatalf("got %d polls and output %q, want 2 polls and %q", polls, out.String(), want)
	}
	trace := diagnostics.String()
	if !strings.Contains(trace, "poll 1: matched=2") || !strings.Contains(trace, "ambiguous_code=1") || !strings.Contains(trace, "poll 2: matched=1") {
		t.Fatalf("missing poll diagnostics: %s", trace)
	}
	for _, private := range []string{"Private text", "000001", "000002", "000003", "000004", "000005"} {
		if strings.Contains(trace, private) {
			t.Fatal("diagnostics included private message data")
		}
	}
}

func TestOTPDebugIsOptInAndKeepsCredentialsOutOfOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	dir := filepath.Join(home, "leo-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const credential = "example-private-app-password"
	const contents = "otp:\n  accounts:\n    gmail:\n      default_mailbox: personal\n      mailboxes:\n" +
		"        personal:\n          email: personal@example.com\n" +
		"        work:\n          app_password: " + credential + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		cmd := newOTPCommand()
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		var stdout, stderr strings.Builder
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		args := []string{"private-search-keyword", "--mailbox", "work"}
		if enabled {
			args = append(args, "--debug")
		}
		cmd.SetArgs(args)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "otp.accounts.gmail.mailboxes.work.email") {
			t.Fatalf("expected missing email error for work mailbox, got %v", err)
		}
		trace := stderr.String()
		if stdout.Len() != 0 || (trace != "") != enabled {
			t.Fatalf("debug=%t: unexpected output placement", enabled)
		}
		if enabled && !strings.Contains(trace, "email_set=false app_password_set=true") {
			t.Fatal("missing config diagnostics")
		}
		if strings.Contains(trace, credential) || strings.Contains(trace, args[0]) || strings.Contains(err.Error(), credential) {
			t.Fatal("output contained credentials or private query data")
		}
	}
}
