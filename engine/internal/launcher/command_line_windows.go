//go:build windows

package launcher

import "strings"

func commandLineArguments(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, quoteWindowsArgument(arg))
	}
	return strings.Join(quoted, " ")
}

func quoteWindowsArgument(arg string) string {
	needsQuote := arg == ""
	for _, ch := range arg {
		if ch == ' ' || ch == '\t' || ch == '"' {
			needsQuote = true
			break
		}
	}
	if !needsQuote {
		return arg
	}
	output := `"`
	backslashes := 0
	for _, ch := range arg {
		switch ch {
		case '\\':
			backslashes++
		case '"':
			output += strings.Repeat("\\", backslashes*2+1)
			output += `"`
			backslashes = 0
		default:
			output += strings.Repeat("\\", backslashes)
			output += string(ch)
			backslashes = 0
		}
	}
	output += strings.Repeat("\\", backslashes*2)
	output += `"`
	return output
}
