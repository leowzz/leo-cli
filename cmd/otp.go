package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/leo/leo-cli/internal/otp"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(newOTPCommand())
}

func newOTPCommand() *cobra.Command {
	var provider, mailbox, recipient, codeFormat string
	var minutes int
	var wait time.Duration
	var verbose, origin, watch bool
	cmd := &cobra.Command{
		Use:   "otp [KEYWORD]",
		Short: "Find recent email verification codes",
		Long: "Find verification codes in recent inbox mail. Match KEYWORD in the sender, subject or body.\n" +
			"Print the local send time, minutes ago (e.g. -5m), and code, one line per matching email.\n" +
			"Use -O/--origin to print the send time, subject and decoded body of matching emails.\n" +
			"Omit KEYWORD to list recent emails without a keyword filter. Email listing defaults to the last five minutes.\n" +
			"Use --watch to keep listening for new mail until Ctrl+C. --wait queries once, then pauses two seconds between queries.\n" +
			"\nGmail setup:\n" +
			"1. Enable 2-Step Verification. App password instructions: https://support.google.com/accounts/answer/185833?hl=zh-Hans\n" +
			"2. Create an app password for the Gmail account you want to query: https://myaccount.google.com/apppasswords\n" +
			"3. Set email and app_password for that mailbox under otp.accounts.gmail.mailboxes in ~/.config/leo-cli/config.yaml.",
		Example: "  leo otp example -a gmail --mailbox work -u testuser --watch\n  leo otp example -a gmail -u testuser -O\n  leo otp -a gmail -u testuser -m 30",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var keyword string
			if len(args) > 0 {
				keyword = strings.TrimSpace(args[0])
				if keyword == "" {
					return fmt.Errorf("keyword must not be empty")
				}
			}
			showMail := origin || keyword == ""
			digits := 0
			lookbackMinutes := minutes
			if showMail {
				if !cmd.Flags().Changed("minutes") {
					lookbackMinutes = 5
				}
			} else {
				var err error
				digits, err = otpDigitCount(codeFormat)
				if err != nil {
					return err
				}
			}
			if lookbackMinutes <= 0 || uint64(lookbackMinutes) > uint64((1<<63-1)/time.Minute) {
				return fmt.Errorf("--minutes must be a positive number of minutes")
			}
			watching := cmd.Flags().Changed("wait")
			if watching && wait <= 0 {
				return fmt.Errorf("--wait must be a positive duration, for example 30s")
			}
			selected := strings.TrimSpace(mailbox)
			if cmd.Flags().Changed("mailbox") && selected == "" {
				return fmt.Errorf("--mailbox must be a configured mailbox name")
			}

			stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if watch && !showMail {
				if display := newOTPWatchDisplay(stdout); display != nil {
					defer display.close()
					stderr = display.diagnostics(stderr)
					stdout = display
				}
			}
			var debug otp.DebugLog
			if verbose {
				debug = log.New(stderr, "otp: ", log.Ltime).Printf
			}
			name := strings.ToLower(strings.TrimSpace(provider))
			matcher := otp.Matcher{Keyword: keyword, Recipient: strings.TrimSpace(recipient), Digits: digits, Origin: showMail}
			debug.Printf("provider=%q lookback=%dm digits=%d recipient_filter=%t wait=%s origin=%t keyword_filter=%t watch=%t",
				name, lookbackMinutes, digits, matcher.Recipient != "", wait, showMail, keyword != "", watch)
			debug.Printf("loading config.yaml")
			cfg, err := loadConfig()
			if err != nil {
				// YAML decoder errors can include values from the configuration.
				return fmt.Errorf("could not load config.yaml; check that the file is readable and the YAML is valid")
			}
			account, accountPath, err := cfg.OTP.ResolveMailbox(name, selected)
			if err != nil {
				return err
			}
			debug.Printf("config loaded: email_set=%t app_password_set=%t", strings.TrimSpace(account.Email) != "", strings.TrimSpace(account.AppPassword) != "")

			ctx, stop := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var inbox otp.Inbox
			var next func() error
			if watch {
				watcher := otp.NewWatcher(ctx, name, account.Email, account.AppPassword, debug, func(delay time.Duration) {
					fmt.Fprintf(stderr, "邮箱连接中断，%s 后重连。\n", delay)
				})
				inbox, next = watcher, watcher.Wait
			} else {
				timeout := 15 * time.Second
				if watching {
					timeout = wait
				}
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
				inbox, err = otp.Open(ctx, name, account.Email, account.AppPassword, debug)
				if watching {
					next = func() error { return waitOTPPoll(ctx, 2*time.Second) }
				}
			}
			if err == nil {
				defer inbox.Close()
				err = runOTP(ctx, inbox, matcher, time.Duration(lookbackMinutes)*time.Minute, next, stdout, debug)
			}
			if errors.Is(err, otp.ErrMissingCredentials) {
				return fmt.Errorf("configure %s.email and %s.app_password in config.yaml", accountPath, accountPath)
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				debug.Printf("query canceled")
				return nil
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				debug.Printf("query deadline reached")
				if err != nil {
					return fmt.Errorf("inbox query timed out")
				}
			}
			return err
		},
	}
	cmd.Flags().StringVarP(&provider, "account", "a", "gmail", "Mail provider (gmail)")
	cmd.Flags().StringVar(&mailbox, "mailbox", "", "Select a mailbox by its name in config.yaml")
	cmd.Flags().StringVarP(&recipient, "user", "u", "", "Match this text in the recipient")
	cmd.Flags().StringVarP(&codeFormat, "code", "c", "6d", "Code format, for example 4d for four digits")
	cmd.Flags().IntVarP(&minutes, "minutes", "m", 3, "Look back this many minutes (5 when listing emails)")
	cmd.Flags().BoolVarP(&origin, "origin", "O", false, "Print matching emails with send time, subject and decoded body")
	cmd.Flags().DurationVar(&wait, "wait", 0, "Keep checking for new mail for this duration, for example 30s")
	cmd.Flags().BoolVar(&watch, "watch", false, "Keep listening for new mail until Ctrl+C, reconnecting if needed")
	cmd.MarkFlagsMutuallyExclusive("wait", "watch")
	cmd.Flags().BoolVar(&verbose, "debug", false, "Show connection and filtering diagnostics on stderr")
	return cmd
}

func otpDigitCount(format string) (int, error) {
	length, ok := strings.CutSuffix(format, "d")
	digits, err := strconv.Atoi(length)
	if !ok || err != nil || digits <= 0 || strconv.Itoa(digits) != length {
		return 0, fmt.Errorf("--code must be a positive digit count followed by d, for example 6d")
	}
	return digits, nil
}

// With no next function, perform one query. Otherwise wait between queries.
func runOTP(ctx context.Context, inbox otp.Inbox, matcher otp.Matcher, lookback time.Duration, next func() error, stdout io.Writer, debug otp.DebugLog) error {
	completed := false
	var messageNumber int
	renderer := lipgloss.NewRenderer(stdout)
	live, _ := stdout.(*otpWatchDisplay)
	if live != nil {
		renderer = lipgloss.NewRenderer(live.out)
	}
	timeStyle := renderer.NewStyle().Foreground(lipgloss.Color("3"))
	codeStyle := renderer.NewStyle().Foreground(lipgloss.Color("2"))
	var mailHeader, mailSubject lipgloss.Style
	if matcher.Origin {
		mailHeader = renderer.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
		mailSubject = renderer.NewStyle().Bold(true)
	}
	for poll := 1; ; poll++ {
		var results []otp.Result
		var counts [otp.MatchAmbiguousCode + 1]int
		started := time.Now()
		since := started.Add(-lookback)
		if debug != nil {
			debug.Printf("poll %d: checking mail received since %s", poll, since.Format(time.RFC3339))
		}
		err := inbox.Recent(since, func(received time.Time, raw io.Reader) {
			result, status := matcher.Match(received, raw)
			counts[status]++
			if status == otp.MatchFound {
				results = append(results, result)
			}
		})
		if debug != nil {
			debug.Printf("poll %d: matched=%d recipient_mismatch=%d keyword_mismatch=%d no_code=%d ambiguous_code=%d unreadable=%d complete=%t elapsed=%s",
				poll, counts[otp.MatchFound], counts[otp.MatchRecipientMismatch], counts[otp.MatchKeywordMismatch],
				counts[otp.MatchNoCode], counts[otp.MatchAmbiguousCode], counts[otp.MatchUnreadable], err == nil, time.Since(started).Round(time.Millisecond))
		}
		sort.SliceStable(results, func(i, j int) bool {
			return results[i].SentAt.Before(results[j].SentAt)
		})
		now := time.Now()
		for _, result := range results {
			sent := timeStyle.Render(result.SentAt.Local().Format(time.DateTime))
			var err error
			if matcher.Origin {
				messageNumber++
				header := mailHeader.Render(fmt.Sprintf("── 邮件 %02d ────────────────────", messageNumber))
				err = printOriginMail(stdout, result, header, sent, mailSubject)
			} else if live != nil {
				err = live.printCode(now, result.SentAt, sent, codeStyle.Render(result.Code))
			} else {
				_, err = fmt.Fprintf(stdout, "%s\t%s\t%s\n", sent, otpAge(now, result.SentAt), codeStyle.Render(result.Code))
			}
			if err != nil {
				return err
			}
		}
		if next != nil && completed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil
		}
		if next == nil || (err != nil && !errors.Is(err, otp.ErrWatchInterrupted)) {
			return err
		}
		completed = true
		if err := next(); err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil
			}
			return err
		}
	}
}

func waitOTPPoll(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return ctx.Err()
}

func printOriginMail(out io.Writer, result otp.Result, header, sent string, subjectStyle lipgloss.Style) error {
	subject := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, result.Subject))
	if subject == "" {
		subject = "（无标题）"
	}
	body := strings.ReplaceAll(result.Body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.Map(func(r rune) rune {
		// Keep line breaks and tabs, while preventing mail from controlling the terminal.
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, body)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	_, err := fmt.Fprintf(out, "%s\n%s\n时间：%s\n\n%s\n",
		header, subjectStyle.Render("标题："+subject), sent, body)
	return err
}
