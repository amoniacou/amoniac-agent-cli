package main

import "strings"

func shellQuote(text string) string {
	if text == "" {
		return "''"
	}
	if strings.IndexFunc(text, isUnsafeShellRune) < 0 {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

func isUnsafeShellRune(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return false
	}
	return !strings.ContainsRune("_@%+=:,./-", r)
}
