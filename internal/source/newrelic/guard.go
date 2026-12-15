package newrelic

import (
	"errors"
	"fmt"
)

// ErrNotReadOnly is returned for any GraphQL document that is not a pure query.
var ErrNotReadOnly = errors.New("newrelic: refusing non-query GraphQL operation (this tool is read-only)")

// CheckReadOnly scans a GraphQL document and returns an error unless every
// top-level definition is a query (named, anonymous or shorthand "{ ... }") or
// a fragment. Mutations and subscriptions are refused. The scan skips
// comments and string literals, so a field or string that merely contains the
// word "mutation" is fine.
func CheckReadOnly(doc string) error {
	n := len(doc)
	depth := 0
	defStart := true // next top-level token starts a definition
	seen := false
	for i := 0; i < n; {
		c := doc[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',':
			i++
		case c == 0xEF && i+2 < n && doc[i+1] == 0xBB && doc[i+2] == 0xBF: // BOM
			i += 3
		case c == '#':
			for i < n && doc[i] != '\n' {
				i++
			}
		case c == '"':
			if i+2 < n && doc[i+1] == '"' && doc[i+2] == '"' { // block string
				i += 3
				for i < n && !(doc[i] == '"' && i+2 < n && doc[i+1] == '"' && doc[i+2] == '"') {
					if doc[i] == '\\' && i+3 < n && doc[i+1] == '"' && doc[i+2] == '"' && doc[i+3] == '"' {
						i += 4
						continue
					}
					i++
				}
				i += 3
			} else {
				i++
				for i < n && doc[i] != '"' {
					if doc[i] == '\\' {
						i++
					}
					i++
				}
				i++
			}
		case c == '{':
			if depth == 0 && defStart { // anonymous shorthand query
				defStart = false
				seen = true
			}
			depth++
			i++
		case c == '(' || c == '[':
			depth++
			i++
		case c == '}' || c == ')' || c == ']':
			depth--
			if depth < 0 {
				return errors.New("newrelic: malformed GraphQL document (unbalanced brackets)")
			}
			if depth == 0 && c == '}' {
				defStart = true
			}
			i++
		case isNameStart(c):
			j := i
			for j < n && isNameChar(doc[j]) {
				j++
			}
			name := doc[i:j]
			if depth == 0 && defStart {
				defStart = false
				seen = true
				switch name {
				case "query", "fragment":
				case "mutation", "subscription":
					return fmt.Errorf("%w: found %q operation", ErrNotReadOnly, name)
				default:
					return fmt.Errorf("%w: unexpected top-level %q", ErrNotReadOnly, name)
				}
			}
			i = j
		default:
			i++
		}
	}
	if depth != 0 {
		return errors.New("newrelic: malformed GraphQL document (unbalanced brackets)")
	}
	if !seen {
		return errors.New("newrelic: empty GraphQL document")
	}
	return nil
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isNameChar(c byte) bool { return isNameStart(c) || (c >= '0' && c <= '9') }
