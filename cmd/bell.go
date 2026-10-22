package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

func newBellCommand() *cobra.Command {
	var message, duration string
	var delay time.Duration
	cmd := &cobra.Command{
		Use:   "bell [DURATION] [MESSAGE...]",
		Short: "Play a system alert sound after a delay",
		Long: "Show a countdown in the terminal, then play a system alert sound and print a message.\n" +
			"Set the duration as an argument or with -t/--time, for example 120m, 3h, 300s, or 2m30s.\n" +
			"Words after the duration are joined into one message; you can also use -m/--message.\n" +
			"Press Ctrl+C to cancel.\n" +
			"macOS displays a notification banner and requires terminal-notifier (brew install terminal-notifier).\n" +
			"Allow terminal-notifier notifications and select Banners in System Settings > Notifications.\n" +
			"Linux requires canberra-gtk-play.",
		Example: "  leo bell 2m 提醒我 123\n  leo bell 2m -m hello\n  leo bell -t 2m30s 提醒我 123\n  leo bell -t 3h",
		Args: func(cmd *cobra.Command, args []string) error {
			timeFlagSet := cmd.Flags().Changed("time")
			var err error
			delay, err = parseBellDelay(args, duration, timeFlagSet)
			if err != nil {
				return err
			}
			messageArgs := args
			if !timeFlagSet {
				messageArgs = args[1:]
			}
			if len(messageArgs) > 0 {
				if cmd.Flags().Changed("message") {
					return fmt.Errorf("specify the message either as trailing words or with --message")
				}
				message = strings.Join(messageArgs, " ")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()
			sound, err := systemBellCommand(ctx, runtime.GOOS, message)
			if err != nil {
				return err
			}
			if sound.Err != nil {
				if runtime.GOOS == "darwin" {
					return fmt.Errorf("macOS 通知需要 terminal-notifier，请先运行 brew install terminal-notifier: %w", sound.Err)
				}
				return fmt.Errorf("system alert sound requires %s: %w", sound.Path, sound.Err)
			}
			stdout := cmd.OutOrStdout()
			interactive := false
			if file, ok := stdout.(*os.File); ok {
				interactive = isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd())
			}
			return runBell(ctx, delay, message, stdout, interactive, func() error {
				output, err := sound.CombinedOutput()
				if err != nil {
					if exitErr, ok := err.(*exec.ExitError); runtime.GOOS == "darwin" && ok && exitErr.ExitCode() == 3 {
						return fmt.Errorf("macOS 通知未获允许，请在“系统设置 → 通知 → terminal-notifier”中允许通知并选择“横幅”")
					}
					return fmt.Errorf("play system alert sound: %w: %s", err, strings.TrimSpace(string(output)))
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVarP(&duration, "time", "t", "", "Delay before ringing, for example 120m, 3h, 300s, or 2m30s")
	cmd.Flags().StringVarP(&message, "message", "m", "时间到了", "Message to display when the timer finishes")
	return cmd
}

func parseBellDelay(args []string, value string, timeFlagSet bool) (time.Duration, error) {
	if !timeFlagSet && len(args) > 0 {
		value = args[0]
	}
	delay, err := time.ParseDuration(value)
	if err != nil || delay <= 0 {
		return 0, fmt.Errorf("duration must be positive, for example 120m, 3h, 300s, or 2m30s")
	}
	return delay, nil
}

func init() {
	rootCmd.AddCommand(newBellCommand())
}

func runBell(ctx context.Context, delay time.Duration, message string, stdout io.Writer, interactive bool, ring func() error) error {
	if err := waitBell(ctx, delay, stdout, interactive); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ring(); err != nil {
		return err
	}
	_, err := fmt.Fprintln(stdout, message)
	return err
}

func waitBell(ctx context.Context, delay time.Duration, stdout io.Writer, interactive bool) error {
	deadline := time.Now().Add(delay)
	var ticks <-chan time.Time
	if interactive {
		if err := printBellCountdown(stdout, delay); err != nil {
			return err
		}
		defer fmt.Fprintln(stdout)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		ticks = ticker.C
	} else if _, err := fmt.Fprintf(stdout, "将在 %s 后响铃，按 Ctrl+C 取消。\n", delay); err != nil {
		return err
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if interactive {
				return printBellCountdown(stdout, 0)
			}
			return nil
		case <-ticks:
			if err := printBellCountdown(stdout, time.Until(deadline)); err != nil {
				return err
			}
		}
	}
}

func printBellCountdown(stdout io.Writer, remaining time.Duration) error {
	seconds := int64(remaining / time.Second)
	if remaining%time.Second > 0 {
		seconds++
	}
	if seconds < 0 {
		seconds = 0
	}
	_, err := fmt.Fprintf(stdout, "\r\033[K剩余 %02d:%02d:%02d，按 Ctrl+C 取消。", seconds/3600, seconds/60%60, seconds%60)
	return err
}

func systemBellCommand(ctx context.Context, goos, message string) (*exec.Cmd, error) {
	switch goos {
	case "darwin":
		return exec.CommandContext(ctx, "terminal-notifier", "-title", "leo", "-message", message, "-sound", "default"), nil
	case "windows":
		return exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`$ErrorActionPreference = 'Stop'; [System.Media.SystemSounds]::Exclamation.Play(); Start-Sleep -Milliseconds 1000`), nil
	case "linux":
		return exec.CommandContext(ctx, "canberra-gtk-play", "--id=bell", "--description=leo timer"), nil
	default:
		return nil, fmt.Errorf("system alert sound is not supported on %s", goos)
	}
}
