package main

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// IDs become file names and are printed, so they stay plain.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

func checkID(what, id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("give -%s as letters, digits, dots, dashes or underscores", what)
	}
	return nil
}

// clean replaces control and invisible formatting characters (escape codes, text-direction
// overrides), so recorded text can't drive or disguise the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}

// cleanLines is clean for our own multi-line messages.
func cleanLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = clean(lines[i])
	}
	return strings.Join(lines, "\n")
}
