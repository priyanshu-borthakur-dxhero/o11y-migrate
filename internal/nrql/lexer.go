package nrql

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokKind int

const (
	tEOF       tokKind = iota
	tIdent             // bare word: keyword, function name or attribute
	tQIdent            // `quoted identifier`
	tString            // 'text' or "text"
	tRawString         // r'text'
	tNumber            // 12, 1.5, .5, 1e6
	tVar               // {{name}}
	tPunct             // ( ) , * + - / % = != <> < > <= >= : ;
)

type token struct {
	kind     tokKind
	text     string // identifier text, unescaped string value, number text, var name, punct
	off, end int    // byte range in the source
}

func (t token) isKw(kw string) bool {
	return t.kind == tIdent && strings.EqualFold(t.text, kw)
}

func (t token) isPunct(s string) bool {
	return t.kind == tPunct && t.text == s
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isIdentPart(r rune) bool {
	return r == '_' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// lex splits src into tokens. The returned slice always ends with a tEOF
// token. It panics with *Error on malformed input (recovered by Parse).
func lex(src string) []token {
	var toks []token
	i := 0
	for i < len(src) {
		r, w := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && w == 1 {
			panic(syntaxErr(src, i, "invalid UTF-8 byte"))
		}
		switch {
		case unicode.IsSpace(r):
			i += w

		case r == '\'' || r == '"':
			val, end := scanQuoted(src, i, byte(r), "string literal")
			toks = append(toks, token{tString, val, i, end})
			i = end

		case r == '`':
			val, end := scanQuoted(src, i, '`', "quoted identifier")
			if val == "" {
				panic(syntaxErr(src, i, "empty quoted identifier"))
			}
			toks = append(toks, token{tQIdent, val, i, end})
			i = end

		case isIdentStart(r):
			j := i + w
			for j < len(src) {
				r2, w2 := utf8.DecodeRuneInString(src[j:])
				if !isIdentPart(r2) {
					break
				}
				j += w2
			}
			word := src[i:j]
			// r'...' raw (regex) string
			if (word == "r" || word == "R") && j < len(src) && (src[j] == '\'' || src[j] == '"') {
				q := src[j]
				k := strings.IndexByte(src[j+1:], q)
				if k < 0 {
					panic(syntaxErr(src, i, "unterminated raw string literal"))
				}
				toks = append(toks, token{tRawString, src[j+1 : j+1+k], i, j + k + 2})
				i = j + k + 2
				continue
			}
			toks = append(toks, token{tIdent, word, i, j})
			i = j

		case isDigit(src[i]) || (src[i] == '.' && i+1 < len(src) && isDigit(src[i+1])):
			end := scanNumber(src, i)
			toks = append(toks, token{tNumber, src[i:end], i, end})
			i = end

		case src[i] == '{' && i+1 < len(src) && src[i+1] == '{':
			k := strings.Index(src[i+2:], "}}")
			if k < 0 {
				panic(syntaxErr(src, i, "unterminated template variable '{{'"))
			}
			name := strings.TrimSpace(src[i+2 : i+2+k])
			if name == "" {
				panic(syntaxErr(src, i, "empty template variable '{{}}'"))
			}
			toks = append(toks, token{tVar, name, i, i + k + 4})
			i += k + 4

		default:
			c := src[i]
			two := ""
			if i+1 < len(src) {
				two = src[i : i+2]
			}
			switch {
			case two == "!=" || two == "<>" || two == "<=" || two == ">=":
				toks = append(toks, token{tPunct, two, i, i + 2})
				i += 2
			case two == "==":
				panic(syntaxErr(src, i, "'==' is not valid NRQL; use '='"))
			case strings.IndexByte("(),*+-/%=<>:;", c) >= 0:
				toks = append(toks, token{tPunct, string(c), i, i + 1})
				i++
			default:
				panic(syntaxErr(src, i, "unexpected character %q", r))
			}
		}
	}
	toks = append(toks, token{tEOF, "", len(src), len(src)})
	return toks
}

// scanQuoted scans a quoted run starting at src[start] (the opening quote).
// Escapes: \\ , \' , \" and \` yield the escaped character; a backslash
// before anything else is kept verbatim (so regex escapes such as \d survive).
func scanQuoted(src string, start int, quote byte, what string) (string, int) {
	var sb strings.Builder
	j := start + 1
	for j < len(src) {
		c := src[j]
		if c == '\\' && j+1 < len(src) {
			n := src[j+1]
			if n == '\\' || n == '\'' || n == '"' || n == '`' {
				sb.WriteByte(n)
				j += 2
				continue
			}
		}
		if c == quote {
			return sb.String(), j + 1
		}
		sb.WriteByte(c)
		j++
	}
	panic(syntaxErr(src, start, "unterminated %s", what))
}

func scanNumber(src string, i int) int {
	j := i
	for j < len(src) && isDigit(src[j]) {
		j++
	}
	if j+1 < len(src) && src[j] == '.' && isDigit(src[j+1]) {
		j++
		for j < len(src) && isDigit(src[j]) {
			j++
		}
	}
	if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
		k := j + 1
		if k < len(src) && (src[k] == '+' || src[k] == '-') {
			k++
		}
		if k < len(src) && isDigit(src[k]) {
			for k < len(src) && isDigit(src[k]) {
				k++
			}
			j = k
		}
	}
	return j
}
