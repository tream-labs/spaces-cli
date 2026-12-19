package cli

import (
	"fmt"
	"os"
	"strings"
)

var colour = func() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}()

func paint(code, text string) string {
	if !colour {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

func heading(format string, args ...any) { fmt.Println(paint("1", fmt.Sprintf(format, args...))) }
func done(format string, args ...any) {
	fmt.Println("  " + paint("32", "✓") + " " + fmt.Sprintf(format, args...))
}
func note(format string, args ...any) {
	fmt.Println("  " + paint("2", "·") + " " + fmt.Sprintf(format, args...))
}
func warn(format string, args ...any) {
	fmt.Println("  " + paint("33", "!") + " " + fmt.Sprintf(format, args...))
}

// shellQuote makes one argument safe to place in a remote shell command.
func shellQuote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// remotePath quotes a path for a remote shell while leaving a leading ~/ for the shell to expand.
func remotePath(path string) string {
	if path == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(path, "~/") {
		return `"$HOME"/` + shellQuote(path[2:])
	}
	return shellQuote(path)
}

func joinInts(values []int) string {
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = fmt.Sprint(value)
	}
	return strings.Join(parts, " ")
}
