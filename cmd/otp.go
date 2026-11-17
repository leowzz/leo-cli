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
	var verbose bool
	cmd := &cobra.Command{
		Use:   "otp KEYWORD",
		Short: "Find recent email verification codes",
		Long: "Find verification codes in recent inbox mail. Match KEYWORD in the sender, subject or body.\n" +
			"Print the local send time and code, one line per matching email.\n" +
			"Configure Gmail mailboxes under otp.accounts.gmail in ~/.config/leo-cli/config.yaml.",
		Example: "  leo otp example -a gmail --mailbox work -u testuser --wait 30s\n  leo otp '登录验证码' -u testuser -m 5 -c 4d",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			keyword := strings.TrimSpace(args[0])
			if keyword == "" {
				return fmt.Errorf("keyword must not be empty")
			}
			digits, err := otpDigitCount(codeFormat)
			if err != nil {
				return err
			}
			if minutes <= 0 || uint64(minutes) > uint64((1<<63-1)/time.Minute) {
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

			var debug otp.DebugLog
			if verbose {
				debug = log.New(cmd.ErrOrStderr(), "otp: ", log.Ltime).Printf
			}
			name := strings.ToLower(strings.TrimSpace(provider))
			matcher := otp.Matcher{Keyword: keyword, Recipient: strings.TrimSpace(recipient), Digits: digits}
			debug.Printf("provider=%q lookback=%dm digits=%d recipient_filter=%t wait=%s", name, minutes, digits, matcher.Recipient != "", wait)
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
			timeout := 15 * time.Second
			if watching {
				timeout = wait
			}
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			inbox, err := otp.Open(ctx, name, account.Email, account.AppPassword, debug)
			if errors.Is(err, otp.ErrMissingCredentials) {
				return fmt.Errorf("configure %s.email and %s.app_password in config.yaml", accountPath, accountPath)
			}
			if err == nil {
				defer inbox.Close()
				var interval time.Duration
				if watching {
					interval = 2 * time.Second
				}
				err = runOTP(ctx, inbox, matcher, time.Duration(minutes)*time.Minute, interval, cmd.OutOrStdout(), debug)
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
	cmd.Flags().IntVarP(&minutes, "minutes", "m", 3, "Look back this many minutes")
	cmd.Flags().DurationVar(&wait, "wait", 0, "Keep checking for new mail for this duration, for example 30s")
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

// An interval of zero performs one query. Otherwise append new results until ctx ends.
func runOTP(ctx context.Context, inbox otp.Inbox, matcher otp.Matcher, lookback, interval time.Duration, stdout io.Writer, debug otp.DebugLog) error {
	completed := false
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
		for _, result := range results {
			if _, err := fmt.Fprintf(stdout, "%s\t%s\n", result.SentAt.Local().Format(time.DateTime), result.Code); err != nil {
				return err
			}
		}
		if interval > 0 && completed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil
		}
		if err != nil || interval == 0 {
			return err
		}
		completed = true
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
			if ctx.Err() != nil {
				return nil
			}
		}
	}
}
