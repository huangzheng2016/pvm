//go:build windows

package desktop

import (
	"os"
	"strings"
)

func executableFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// quoteCommandArg quotes an argument for cmd.exe and PowerShell when it
// holds a character either shell acts on; inside double quotes cmd.exe
// still expands %NAME% and PowerShell $name.
//
// No quoting of a double quote is right for both shells: cmd.exe does
// not read the backslash and takes the quote as the end of the quoted
// part. The app therefore takes no double quote in what a person types
// (appTarget), and a Windows path cannot hold one.
func quoteCommandArg(arg string) string {
	if arg == "" || strings.ContainsAny(arg, " \t\"&|;<>^%()'{}@#,") {
		return quoteArg(arg)
	}
	return arg
}

func quoteShellArg(arg string) string { return quoteArg(arg) }

// quoteArg doubles the backslashes before a double quote and before the
// closing quote, which would otherwise be taken as a literal one.
func quoteArg(arg string) string {
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(arg); i++ {
		switch arg[i] {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, slashes+1))
			slashes = 0
		default:
			slashes = 0
		}
		b.WriteByte(arg[i])
	}
	b.WriteString(strings.Repeat(`\`, slashes))
	b.WriteByte('"')
	return b.String()
}
