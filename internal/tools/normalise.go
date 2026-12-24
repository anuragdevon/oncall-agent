package tools

import (
	"regexp"
	"strings"
)

// Order matters: the first alternative that matches wins. Versions are kept because a change of
// version is a real difference; p99 and http2 are kept because the digit isn't at a word boundary.
var variable = regexp.MustCompile(
	`\bv\d+(?:\.\d+)+\b` +
		`|\b[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\b` +
		`|\b[0-9a-fA-F]{6,}\b` +
		`|_[0-9a-fA-F]{6,}\b` +
		`|_\d+\b` +
		`|\b\d+(?:\.\d+)*`)

// normalise replaces the parts of a message that vary, so repeats of one event group together.
func normalise(msg string) string {
	return variable.ReplaceAllStringFunc(msg, func(m string) string {
		prefix := ""
		if rest, ok := strings.CutPrefix(m, "_"); ok {
			prefix, m = "_", rest
		}
		switch {
		case m[0] == 'v':
			return m
		case strings.Trim(m, "0123456789.") == "":
			return prefix + "<n>"
		case !strings.ContainsAny(m, "0123456789"): // a word spelled in hex letters, like "facade"
			return prefix + m
		default:
			return prefix + "<id>"
		}
	})
}
