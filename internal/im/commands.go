package im

import "strings"

func parseCommand(text string) (cmd, args string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", ""
	}
	text = strings.TrimPrefix(text, "/")
	cmd, args, _ = strings.Cut(text, " ")
	return strings.ToLower(strings.TrimSpace(cmd)), strings.TrimSpace(args)
}
