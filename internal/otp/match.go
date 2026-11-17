package otp

import (
	"io"
	"regexp"
	"strings"
	"time"

	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

type Result struct {
	SentAt  time.Time
	Code    string
	Subject string
	Body    string
}

type Matcher struct {
	Keyword   string
	Recipient string
	Digits    int
	Origin    bool
}

type MatchStatus uint8

const (
	MatchFound MatchStatus = iota
	MatchUnreadable
	MatchRecipientMismatch
	MatchKeywordMismatch
	MatchNoCode
	MatchAmbiguousCode
)

func (m Matcher) Match(received time.Time, raw io.Reader) (Result, MatchStatus) {
	msg, _ := mail.CreateReader(raw)
	if msg == nil {
		return Result{}, MatchUnreadable
	}
	defer msg.Close()

	recipient := strings.ToLower(m.Recipient)
	if recipient != "" && !headerContains(msg.Header, recipient, "To", "Cc", "Bcc", "Delivered-To", "X-Original-To") {
		return Result{}, MatchRecipientMismatch
	}
	keyword := strings.ToLower(m.Keyword)
	matches := keyword == "" || headerContains(msg.Header, keyword, "From", "Sender", "Subject")
	var bodies, plainBodies, htmlBodies []string
	for {
		part, _ := msg.NextPart()
		if part == nil {
			break
		}
		header, inline := part.Header.(*mail.InlineHeader)
		if !inline {
			continue
		}
		mediaType, _, _ := header.ContentType()
		var body string
		switch mediaType {
		case "text/plain":
			data, err := io.ReadAll(part.Body)
			if err != nil {
				continue
			}
			body = string(data)
		case "text/html":
			body = htmlText(part.Body)
		default:
			continue
		}
		matches = matches || strings.Contains(strings.ToLower(body), keyword)
		if !m.Origin {
			bodies = append(bodies, body)
		} else if strings.TrimSpace(body) != "" {
			switch mediaType {
			case "text/plain":
				plainBodies = append(plainBodies, body)
			case "text/html":
				htmlBodies = append(htmlBodies, strings.TrimSpace(body))
			}
		}
	}
	if !matches {
		return Result{}, MatchKeywordMismatch
	}
	sent, _ := msg.Header.Date()
	if sent.IsZero() {
		sent = received
	}
	if m.Origin {
		subject, _ := msg.Header.Subject()
		if len(plainBodies) == 0 {
			plainBodies = htmlBodies
		}
		return Result{SentAt: sent, Subject: subject, Body: strings.Join(plainBodies, "\n\n")}, MatchFound
	}
	code, status := findCode(bodies, m.Digits)
	if status != MatchFound {
		return Result{}, status
	}
	return Result{SentAt: sent, Code: code}, MatchFound
}

func headerContains(header mail.Header, needle string, fields ...string) bool {
	for _, field := range fields {
		value, _ := header.Text(field)
		if strings.Contains(strings.ToLower(value), needle) {
			return true
		}
	}
	return false
}

const codeLabel = `(?:验证码|校验码|动态码|verification\s+code|security\s+code|login\s+code|one[- ]time\s+(?:code|passcode|password)|passcode|\botp\b|\bcode\b)`

var (
	digitRun    = regexp.MustCompile(`[0-9]+(?:[\t\p{Zs}]+[0-9]+)*`)
	labelBefore = regexp.MustCompile(`(?i)` + codeLabel + `(?:\s*(?:is|为|是))?[\s:：=-]*$`)
	labelAfter  = regexp.MustCompile(`(?i)^[\s:：=-]*(?:(?:is|as)\s+)?(?:(?:your|the)\s+)?` + codeLabel)
)

func findCode(bodies []string, digits int) (string, MatchStatus) {
	candidates := make(map[string]struct{})
	labelled := make(map[string]struct{})
	for _, body := range bodies {
		for _, span := range digitRun.FindAllStringIndex(body, -1) {
			start, end := span[0], span[1]
			if (start > 0 && asciiWord(body[start-1])) || (end < len(body) && asciiWord(body[end])) {
				continue
			}
			code := strings.Map(func(r rune) rune {
				if r >= '0' && r <= '9' {
					return r
				}
				return -1
			}, body[start:end])
			if len(code) != digits {
				continue
			}
			candidates[code] = struct{}{}
			if labelBefore.MatchString(body[max(0, start-96):start]) || labelAfter.MatchString(body[end:min(len(body), end+96)]) {
				labelled[code] = struct{}{}
			}
		}
	}
	// Prefer an explicitly labelled code; avoid guessing between unrelated numbers.
	if len(labelled) > 0 {
		candidates = labelled
	}
	if len(candidates) > 1 {
		return "", MatchAmbiguousCode
	}
	for code := range candidates {
		return code, MatchFound
	}
	return "", MatchNoCode
}

func asciiWord(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func htmlText(body io.Reader) string {
	z := html.NewTokenizer(body)
	var text strings.Builder
	hidden := ""
	for {
		switch token := z.Next(); token {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return ""
			}
			return text.String()
		case html.TextToken:
			if hidden == "" {
				text.Write(z.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if hidden != "" {
				if token == html.EndTagToken && tag == hidden {
					hidden = ""
				}
				continue
			}
			switch tag {
			case "head", "script", "style", "template":
				if token == html.StartTagToken {
					hidden = tag
				}
			case "br", "p", "div", "li", "tr", "td", "h1", "h2", "h3":
				text.WriteByte('\n')
			}
		}
	}
}
