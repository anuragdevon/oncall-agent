package logql

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokWord
	tokString
	tokOp // = != < > <= >=
	tokLParen
	tokRParen
	tokComma
	tokKeyword // text is upper case
)

type token struct {
	kind tokenKind
	text string
	pos  int // byte offset of the first character
}

func (t token) is(keyword string) bool { return t.kind == tokKeyword && t.text == keyword }

func (t token) describe() string {
	if t.kind == tokEOF {
		return "the end of the query"
	}
	return fmt.Sprintf("%q", clip(t.text, 40))
}

var keywords = map[string]bool{
	"AND": true, "OR": true, "NOT": true, "IN": true,
	"CONTAINS": true, "SINCE": true, "AGO": true, "EXISTS": true,
}

const delimiters = `()=!<>,"'`

func isWordRune(r rune) bool {
	return !unicode.IsSpace(r) && !strings.ContainsRune(delimiters, r)
}

// tokenise splits a query. A word is any run without spaces, quotes or operators, so
// 30m, 14:03:05, /api/pay and café need no quotes.
func tokenise(in string) ([]token, *SyntaxError) {
	var out []token
	for i := 0; i < len(in); {
		r, size := utf8.DecodeRuneInString(in[i:])
		start := i
		switch {
		case unicode.IsSpace(r):
			i += size
		case r == '(':
			out = append(out, token{tokLParen, "(", start})
			i++
		case r == ')':
			out = append(out, token{tokRParen, ")", start})
			i++
		case r == ',':
			out = append(out, token{tokComma, ",", start})
			i++
		case strings.ContainsRune("=!<>", r):
			op := in[i : i+1]
			if i+1 < len(in) && in[i+1] == '=' {
				op = in[i : i+2]
			}
			i += len(op)
			if op == "==" {
				op = "="
			}
			if op == "!" {
				return nil, errAt(start, `"!" is not an operator on its own; use NOT or !=`)
			}
			out = append(out, token{tokOp, op, start})
		case r == '"' || r == '\'':
			s, n, ok := readString(in[i:])
			if !ok {
				return nil, errAt(start, "this quoted text is never closed; add a matching %c", r)
			}
			out = append(out, token{tokString, s, start})
			i += n
		default:
			end := strings.IndexFunc(in[i:], func(r rune) bool { return !isWordRune(r) })
			if end < 0 {
				end = len(in) - i
			}
			i += end
			word := in[start:i]
			if up := strings.ToUpper(word); keywords[up] {
				out = append(out, token{tokKeyword, up, start})
			} else {
				out = append(out, token{tokWord, word, start})
			}
		}
	}
	return append(out, token{kind: tokEOF, pos: len(in)}), nil
}

// readString reads a quoted string and returns its value and encoded length.
func readString(in string) (value string, n int, ok bool) {
	quote := in[0]
	var b strings.Builder
	for i := 1; i < len(in); i++ {
		switch c := in[i]; {
		case c == quote:
			return b.String(), i + 1, true
		case c == '\\' && i+1 < len(in) && strings.IndexByte(`\"'`, in[i+1]) >= 0:
			i++
			b.WriteByte(in[i])
		default: // any other backslash is literal, so C:\dir works
			b.WriteByte(c)
		}
	}
	return "", 0, false
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max] + "..."
}
