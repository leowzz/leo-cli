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
	t.Setenv("NO_COLOR", "1")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	received := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
	older, newer := received.Add(-5*time.Minute), received.Add(-time.Minute)
	polls := 0
	inbox := otpTestInbox{poll: func(_ time.Time, visit func(time.Time, io.Reader)) error {
		polls++
		if polls == 1 {
			visit(received, strings.NewReader("Date: "+newer.Format(time.RFC1123Z)+"\r\n\r\nLogin code: 000002"))
			visit(received, strings.NewReader("Date: "+older.Format(time.RFC1123Z)+"\r\n\r\nLogin code: 000001"))
			visit(received, strings.NewReader("Subject: Login\r\n\r\nPrivate text: 000004 and 000005"))
		} else {
			visit(received, strings.NewReader("Subject: Login\r\n\r\nCode: 00 00 03"))
			cancel()
		}
		return nil
	}}
	var out, diagnostics strings.Builder
	err := runOTP(ctx, inbox, otp.Matcher{Keyword: "login", Digits: 6}, 3*time.Minute, func() error {
		return waitOTPPoll(ctx, time.Millisecond)
	}, &out, log.New(&diagnostics, "", 0).Printf)
	if err != nil {
		t.Fatal(err)
	}
	want := older.Local().Format(time.DateTime) + "\t-5m\t000001\n" +
		newer.Local().Format(time.DateTime) + "\t-1m\t000002\n" +
		received.Local().Format(time.DateTime) + "\t-0m\t000003\n"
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

func TestOTPOriginPrintsDecodedMessagesWithoutCodes(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	received := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC)
	const mail = "To: testuser@example.com\r\n"
	inbox := otpTestInbox{poll: func(_ time.Time, visit func(time.Time, io.Reader)) error {
		visit(received, strings.NewReader(mail+"From: reveland@example.com\r\nSubject: =?UTF-8?Q?=E6=8F=90=E9=86=92?=\r\n"+
			"Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n"+
			"First line\r\n\r\nSecond line=1B[2J\r\n"))
		visit(received, strings.NewReader(mail+"Date: Tue, 17 Nov 2026 07:59:00 +0000\r\nSubject: Report\r\n"+
			"Content-Type: text/html; charset=UTF-8\r\n\r\n<p>Reveland &amp; friends<br>Next line</p>"))
		visit(received, strings.NewReader("To: someone@example.com\r\nSubject: Reveland\r\n\r\nWrong recipient"))
		visit(received, strings.NewReader(mail+"Subject: Other\r\n\r\nUnrelated mail"))
		return nil
	}}
	want := "── 邮件 01 ────────────────────\n标题：Report\n时间：" + received.Add(-time.Minute).Local().Format(time.DateTime) +
		"\n\nReveland & friends\nNext line\n\n" +
		"── 邮件 02 ────────────────────\n标题：提醒\n时间：" + received.Local().Format(time.DateTime) +
		"\n\nFirst line\n\nSecond line[2J\n\n"
	for _, tt := range []struct {
		keyword, want string
	}{
		{"reveland", want},
		{"", want + "── 邮件 03 ────────────────────\n标题：Other\n时间：" +
			received.Local().Format(time.DateTime) + "\n\nUnrelated mail\n\n"},
	} {
		var out strings.Builder
		err := runOTP(context.Background(), inbox, otp.Matcher{Keyword: tt.keyword, Recipient: "testuser", Origin: true}, 5*time.Minute, nil, &out, nil)
		if err != nil {
			t.Fatal(err)
		}
		if out.String() != tt.want {
			t.Fatalf("keyword %q: output = %q, want %q", tt.keyword, out.String(), tt.want)
		}
	}
}

func TestOTPOriginLookbackFlags(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, tt := range []struct {
		args                    []string
		wantWindow, wantFilters string
	}{
		{[]string{"example"}, "lookback=3m digits=6", "origin=false keyword_filter=true"},
		{[]string{"example", "--origin", "--code", "ignored"}, "lookback=5m digits=0", "origin=true keyword_filter=true"},
		{[]string{"example", "-O"}, "lookback=5m digits=0", "origin=true keyword_filter=true"},
		{[]string{"example", "--watch"}, "lookback=3m digits=6", "origin=false keyword_filter=true watch=true"},
		{[]string{"example", "--origin", "-m", "3"}, "lookback=3m digits=0", "origin=true keyword_filter=true"},
		{nil, "lookback=5m digits=0", "origin=true keyword_filter=false"},
		{[]string{"-a", "gmail", "-u", "testuser", "-m", "30"}, "lookback=30m digits=0 recipient_filter=true", "origin=true keyword_filter=false"},
	} {
		cmd := newOTPCommand()
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		var stderr strings.Builder
		cmd.SetErr(&stderr)
		cmd.SetArgs(append([]string{"--debug"}, tt.args...))
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "otp.accounts.gmail.email") {
			t.Fatalf("expected unconfigured account, got %v", err)
		}
		if trace := stderr.String(); !strings.Contains(trace, tt.wantWindow) || !strings.Contains(trace, tt.wantFilters) {
			t.Fatalf("args %v: diagnostics = %q, want %q and %q", tt.args, trace, tt.wantWindow, tt.wantFilters)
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
