package otp

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestMatcher(t *testing.T) {
	const headers = "From: Example <auth@example.com>\r\nTo: Login <alias@example.net>\r\nDelivered-To: inbox@example.net\r\n"
	received := time.Date(2026, 11, 17, 0, 5, 0, 0, time.UTC)
	htmlBody := "<head><style>.ref { content:'999999'; }</style></head>" +
		"<p>登录验证码：<b>0&nbsp;1</b>&#32;2&#8239;3 4 5</p><footer>参考编号 999999</footer>"
	tests := []struct {
		name, raw, keyword, recipient, want string
		digits                              int
	}{
		{"sender and recipient", headers + "\r\nCode: 00 12 34", "EXAMPLE", "ALIAS", "001234", 6},
		{"recipient mismatch", headers + "\r\nCode: 012345", "example", "other", "", 6},
		{"keyword mismatch", headers + "\r\nCode: 012345", "other", "alias", "", 6},
		{"body and delivered to", headers + "\r\n登录验证码是0123。", "登录", "inbox", "0123", 4},
		{"too many digits", headers + "\r\nCode: 0 1 2 3 4 5 6", "example", "", "", 6},
		{"unlabelled code", headers + "\r\nPhrase followed by 012345.", "example", "", "012345", 6},
		{"ambiguous numbers", headers + "\r\n012345 and 987654.", "example", "", "", 6},
		{"label after code", headers + "\r\nReference 999999. Use 012345 as your verification code.", "example", "", "012345", 6},
		{"encoded HTML", headers + "Content-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
			base64.StdEncoding.EncodeToString([]byte(htmlBody)), "登录", "alias", "012345", 6},
		{"quoted printable", headers + "Content-Transfer-Encoding: quoted-printable\r\n\r\nCode: 012=\r\n345", "example", "", "012345", 6},
		{"attachment ignored", headers + "Content-Type: multipart/mixed; boundary=mail\r\n\r\n" +
			"--mail\r\nContent-Type: text/plain\r\n\r\nNo code\r\n" +
			"--mail\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=x.txt\r\n\r\nCode: 012345\r\n--mail--\r\n", "example", "", "", 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := Matcher{Keyword: tt.keyword, Recipient: tt.recipient, Digits: tt.digits}
			result, status := m.Match(received, strings.NewReader(tt.raw))
			ok := status == MatchFound
			if ok != (tt.want != "") || result.Code != tt.want {
				t.Fatalf("Match() = %#v, %v; want %q", result, ok, tt.want)
			}
			if ok && !result.SentAt.Equal(received) {
				t.Fatalf("missing Date should fall back to received time, got %v", result.SentAt)
			}
		})
	}
}
