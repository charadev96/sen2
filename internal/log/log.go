package log

import (
	"fmt"
	"io"
	stdlog "log"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	ansiReset   = "\033[0m"
	ansiGrey    = "\033[90m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiRed     = "\033[31m"
	ansiBoldRed = "\033[1;31m"
)

var (
	mu       sync.Mutex
	out      io.Writer = os.Stderr
	useColor           = isTTY(os.Stderr)
)

func init() {
	stdlog.SetFlags(0)
	stdlog.SetOutput(stdBridge{})
}

type stdBridge struct{}

func (stdBridge) Write(p []byte) (int, error) {
	if msg := strings.TrimSpace(string(p)); msg != "" {
		Warnf("%s", msg)
	}
	return len(p), nil
}

// SetOutput sets the destination writer for log output and updates TTY color detection.
func SetOutput(w io.Writer) {
	if w == nil {
		w = os.Stderr
	}
	mu.Lock()
	out = w
	useColor = isTTY(w)
	mu.Unlock()
}

// Info logs an informational message.
func Info(args ...any) {
	write("inf", ansiGreen, false, fmt.Sprint(args...))
}

// Infof logs a formatted informational message.
func Infof(format string, args ...any) {
	write("inf", ansiGreen, false, fmt.Sprintf(format, args...))
}

// Warn logs a warning message.
func Warn(args ...any) {
	write("wrn", ansiYellow, false, fmt.Sprint(args...))
}

// Warnf logs a formatted warning message.
func Warnf(format string, args ...any) {
	write("wrn", ansiYellow, false, fmt.Sprintf(format, args...))
}

// Error logs an error message.
func Error(args ...any) {
	write("err", ansiRed, true, fmt.Sprint(args...))
}

// Errorf logs a formatted error message.
func Errorf(format string, args ...any) {
	write("err", ansiRed, true, fmt.Sprintf(format, args...))
}

// Fatal logs a fatal error message and exits with status 1.
func Fatal(args ...any) {
	write("ftl", ansiBoldRed, true, fmt.Sprint(args...))
	os.Exit(1)
}

// Fatalf logs a formatted fatal error message and exits with status 1.
func Fatalf(format string, args ...any) {
	write("ftl", ansiBoldRed, true, fmt.Sprintf(format, args...))
	os.Exit(1)
}

func write(level, color string, colorMsg bool, msg string) {
	msg = strings.TrimRight(msg, "\r\n")
	ts := time.Now().Format(time.TimeOnly)

	mu.Lock()
	defer mu.Unlock()

	if useColor {
		if colorMsg {
			fmt.Fprintf(out, "%s%s%s %s%s %s%s\n", ansiGrey, ts, ansiReset, color, level, msg, ansiReset)
		} else {
			fmt.Fprintf(out, "%s%s%s %s%s%s %s\n", ansiGrey, ts, ansiReset, color, level, ansiReset, msg)
		}
		return
	}
	fmt.Fprintf(out, "%s %s %s\n", ts, level, msg)
}

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
