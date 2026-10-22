package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func TestBellRejectsInvalidDuration(t *testing.T) {
	for _, args := range [][]string{nil, {"2"}, {"0m"}, {"--", "-2m"}, {"999999999999h"}, {"-t", "0s"}, {"-t", "-3h"}, {"-t", ""}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := newBellCommand()
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil {
				t.Fatal("expected an argument error")
			}
		})
	}
}

func TestBellTrailingMessage(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"2m", "提醒我", "123"}, "提醒我 123"},
		{[]string{"-t", "2m", "提醒我", "123"}, "提醒我 123"},
		{[]string{"2m", "提醒我  123"}, "提醒我  123"},
		{[]string{"2m", "-m", "hello"}, "hello"},
		{[]string{"-t", "2m", "-m", "hello"}, "hello"},
		{[]string{"2m"}, "时间到了"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			cmd := newBellCommand()
			cmd.RunE = func(cmd *cobra.Command, args []string) error {
				got, err := cmd.Flags().GetString("message")
				if err != nil || got != tt.want {
					t.Fatalf("message = %q, error = %v, want %q", got, err, tt.want)
				}
				return nil
			}
			cmd.SetArgs(tt.args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBellRejectsConflictingMessages(t *testing.T) {
	cmd := newBellCommand()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"2m", "提醒我", "123", "-m", "hello"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "specify the message") {
		t.Fatalf("error = %v, want conflicting message error", err)
	}
}

func TestBellDurationFormsAndFlags(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  time.Duration
	}{
		{"120m", 120 * time.Minute},
		{"3h", 3 * time.Hour},
		{"300s", 300 * time.Second},
		{"2m30s", 150 * time.Second},
	} {
		t.Run(tt.value, func(t *testing.T) {
			got, err := parseBellDelay(nil, tt.value, true)
			if err != nil || got != tt.want {
				t.Fatalf("delay = %s, error = %v, want %s", got, err, tt.want)
			}
			for _, args := range [][]string{{tt.value, "-m", "hello"}, {"-t", tt.value, "-m", "hello"}, {"--time", tt.value, "--message", "hello"}} {
				cmd := newBellCommand()
				cmd.RunE = func(cmd *cobra.Command, args []string) error { return nil }
				cmd.SetArgs(args)
				if err := cmd.Execute(); err != nil {
					t.Fatalf("args %q: %v", args, err)
				}
			}
		})
	}
}

func TestRunBellWaitsThenRingsWithMessage(t *testing.T) {
	var stdout bytes.Buffer
	started := time.Now()
	delay := 10 * time.Millisecond
	calls := 0
	err := runBell(context.Background(), delay, "hello", &stdout, true, func() error {
		calls++
		if time.Since(started) < delay {
			t.Fatal("rang before the delay elapsed")
		}
		return nil
	})
	if err != nil || calls != 1 || !strings.HasSuffix(stdout.String(), "hello\n") {
		t.Fatalf("err = %v, calls = %d, output = %q", err, calls, stdout.String())
	}
}

func TestRunBellCancellationDoesNotRing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runBell(ctx, time.Hour, "hello", &stdout, true, func() error {
			return errors.New("unexpected ring")
		})
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if strings.Contains(stdout.String(), "hello") {
			t.Fatalf("canceled timer printed message: %q", stdout.String())
		}
	case <-time.After(time.Second):
		t.Fatal("timer did not cancel promptly")
	}
}

func TestRunBellReportsSoundFailure(t *testing.T) {
	want := errors.New("sound failed")
	err := runBell(context.Background(), time.Nanosecond, "hello", io.Discard, false, func() error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestBellCountdownUpdatesUntilZero(t *testing.T) {
	var stdout bytes.Buffer
	err := waitBell(context.Background(), 1100*time.Millisecond, &stdout, true)
	if err != nil {
		t.Fatal(err)
	}
	output := stdout.String()
	for _, want := range []string{"剩余 00:00:02", "剩余 00:00:01", "剩余 00:00:00"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output = %q, missing %q", output, want)
		}
	}
	if !strings.HasSuffix(output, "\n") {
		t.Fatalf("countdown did not finish its line: %q", output)
	}
}

func TestBellRedirectedOutputHasNoCountdownEscapes(t *testing.T) {
	var stdout bytes.Buffer
	err := runBell(context.Background(), time.Nanosecond, "hello", &stdout, false, func() error { return nil })
	if err != nil || strings.ContainsAny(stdout.String(), "\r\033") || !strings.HasSuffix(stdout.String(), "hello\n") {
		t.Fatalf("error = %v, output = %q", err, stdout.String())
	}
}

func TestSystemBellSendsMacNotificationWithMessageAndSound(t *testing.T) {
	message := "hello\"\nbeep 10\n--test\\世界"
	cmd, err := systemBellCommand(context.Background(), "darwin", message)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"terminal-notifier", "-title", "leo", "-message", message, "-sound", "default"}
	if strings.Join(cmd.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("notification arguments = %q, want %q", cmd.Args, want)
	}
}
