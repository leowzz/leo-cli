package cmd

import (
	"bytes"
	"testing"
	"time"
)

func TestOTPWatchUpdatesOnlyVisibleAgeFields(t *testing.T) {
	var out bytes.Buffer
	d := &otpWatchDisplay{out: &out, size: func() (int, int, error) { return 80, 4, nil }}
	now := time.Date(2026, 11, 17, 16, 0, 0, 0, time.UTC)
	for _, sent := range []time.Time{now.Add(-2 * time.Minute), now.Add(-time.Minute), now} {
		if err := d.printCode(now, sent, sent.Format(time.DateTime), "012345"); err != nil {
			t.Fatal(err)
		}
	}
	d.refresh(now.Add(59 * time.Second))
	if bytes.ContainsRune(out.Bytes(), '\x1b') {
		t.Fatal("display refreshed before the minutes changed")
	}

	// A diagnostic shares the screen, so the oldest code has scrolled off.
	notes := otpWatchNotes{display: d, out: &out}
	if _, err := notes.Write([]byte("邮箱连接中断，2s 后重连。\n")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	d.refresh(now.Add(time.Minute))
	want := "\x1b7\x1b[2A\x1b[22G-1m\x1b[A\x1b[22G-2m\x1b8"
	if got := out.String(); got != want {
		t.Fatalf("refresh = %q, want %q", got, want)
	}
}
