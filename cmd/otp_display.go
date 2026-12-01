package cmd

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

// Leave room for the largest minute count representable by time.Duration.
const otpAgeWidth = 11

type otpWatchRow struct {
	sentAt time.Time
	age    string
	line   int
	column int
}

// Only rows still on screen can be edited. Never move the cursor into scrollback.
type otpWatchDisplay struct {
	out  io.Writer
	size func() (width, height int, err error)
	stop chan struct{}
	done chan struct{}

	mu            sync.Mutex
	width, height int
	line          int
	rows          []otpWatchRow
}

func newOTPWatchDisplay(out io.Writer) *otpWatchDisplay {
	file, ok := out.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" || !term.IsTerminal(file.Fd()) {
		return nil
	}
	d := &otpWatchDisplay{
		out: out, size: func() (int, int, error) { return term.GetSize(file.Fd()) },
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go func() {
		defer close(d.done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-d.stop:
				return
			case <-ticker.C:
				d.refresh(time.Now())
			}
		}
	}()
	return d
}

func (d *otpWatchDisplay) close() {
	close(d.stop)
	<-d.done
}

func otpAge(now, sent time.Time) string {
	return fmt.Sprintf("-%dm", max(0, now.Sub(sent)/time.Minute))
}

func (d *otpWatchDisplay) printCode(now, sentAt time.Time, sent, code string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.updateSize()
	age := otpAge(now, sentAt)
	column := ansi.StringWidth(sent) + 3
	if d.height < 2 || column-1+otpAgeWidth+2+ansi.StringWidth(code) > d.width {
		// Wrapped rows cannot be addressed reliably with relative cursor movement.
		d.rows = d.rows[:0]
		_, err := fmt.Fprintf(d.out, "%s\t%s\t%s\n", sent, age, code)
		return err
	}
	if _, err := fmt.Fprintf(d.out, "%s  %-*s  %s\n", sent, otpAgeWidth, age, code); err != nil {
		d.rows = d.rows[:0]
		return err
	}
	d.rows = append(d.rows, otpWatchRow{sentAt: sentAt, age: age, line: d.line, column: column})
	d.advance(1)
	return nil
}

func (d *otpWatchDisplay) refresh(now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.rows) == 0 {
		return
	}
	d.updateSize()
	var update strings.Builder
	previous := d.line
	for i := len(d.rows) - 1; i >= 0; i-- {
		row := &d.rows[i]
		age := otpAge(now, row.sentAt)
		if age == row.age {
			continue
		}
		if update.Len() == 0 {
			update.WriteString(ansi.SaveCursor)
		}
		update.WriteString(ansi.CursorUp(previous - row.line))
		update.WriteString(ansi.CursorHorizontalAbsolute(row.column))
		update.WriteString(age)
		if len(age) < len(row.age) {
			update.WriteString(strings.Repeat(" ", len(row.age)-len(age)))
		}
		previous, row.age = row.line, age
	}
	if update.Len() != 0 {
		update.WriteString(ansi.RestoreCursor)
		if _, err := io.WriteString(d.out, update.String()); err != nil {
			d.rows = d.rows[:0]
		}
	}
}

func (d *otpWatchDisplay) updateSize() {
	width, height, err := d.size()
	if err != nil {
		width, height = 0, 0
	}
	if d.width != width || d.height != height {
		// The terminal can reflow existing lines on resize, invalidating their positions.
		d.width, d.height = width, height
		d.rows = d.rows[:0]
	}
}

func (d *otpWatchDisplay) advance(lines int) {
	d.line += lines
	for len(d.rows) > 0 && d.line-d.rows[0].line >= d.height {
		d.rows = d.rows[1:]
	}
}

func (d *otpWatchDisplay) diagnostics(out io.Writer) io.Writer {
	stderr, ok := out.(*os.File)
	if !ok {
		return out
	}
	stdout, ok := d.out.(*os.File)
	if !ok {
		return out
	}
	a, errA := stdout.Stat()
	b, errB := stderr.Stat()
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return out
	}
	return otpWatchNotes{display: d, out: out}
}

// Write accounts for diagnostics printed on the same terminal as the codes.
type otpWatchNotes struct {
	display *otpWatchDisplay
	out     io.Writer
}

func (notes otpWatchNotes) Write(p []byte) (int, error) {
	d := notes.display
	d.mu.Lock()
	defer d.mu.Unlock()
	d.updateSize()
	n, err := notes.out.Write(p)
	if err != nil || n != len(p) || d.width <= 0 || len(p) == 0 || p[len(p)-1] != '\n' || strings.ContainsAny(string(p), "\t\r\x1b") {
		d.rows = d.rows[:0]
	} else {
		for _, line := range strings.Split(string(p[:len(p)-1]), "\n") {
			d.advance(1 + strings.Count(ansi.Hardwrap(line, d.width, true), "\n"))
		}
	}
	return n, err
}

// Non-code writes have no known cursor position.
func (d *otpWatchDisplay) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rows = d.rows[:0]
	return d.out.Write(p)
}
