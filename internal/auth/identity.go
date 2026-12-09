package auth

import "strings"

func NormalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func EmailsEquivalent(a, b string) bool {
	return NormalizeEmail(a) == NormalizeEmail(b)
}
