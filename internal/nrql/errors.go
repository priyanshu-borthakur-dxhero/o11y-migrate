package nrql

import (
	"fmt"
	"unicode/utf8"
)

// Error is a syntax error. Line and Col are 1-based; Col counts characters
// (runes), not bytes. Offset is the 0-based byte offset into the source.
type Error struct {
	Line, Col int
	Offset    int
	Msg       string
}

func (e *Error) Error() string {
	return fmt.Sprintf("nrql: line %d, column %d: %s", e.Line, e.Col, e.Msg)
}

// UnsupportedError reports NRQL that is valid but deliberately not modelled by
// this package (see doc.go for the list). The translator should mark the
// item "manual" and quote Construct and Reason in the report.
type UnsupportedError struct {
	Line, Col int
	Offset    int
	Construct string // e.g. "LOOKUP"
	Reason    string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("nrql: line %d, column %d: unsupported construct %s: %s", e.Line, e.Col, e.Construct, e.Reason)
}

// lineCol converts a byte offset into a 1-based line and column.
func lineCol(src string, off int) (line, col int) {
	if off > len(src) {
		off = len(src)
	}
	line, col = 1, 1
	for i := 0; i < off; {
		if src[i] == '\n' {
			line++
			col = 1
			i++
			continue
		}
		_, w := utf8.DecodeRuneInString(src[i:])
		col++
		i += w
	}
	return line, col
}

func syntaxErr(src string, off int, format string, args ...any) *Error {
	l, c := lineCol(src, off)
	return &Error{Line: l, Col: c, Offset: off, Msg: fmt.Sprintf(format, args...)}
}

func unsupportedErr(src string, off int, construct, reason string) *UnsupportedError {
	l, c := lineCol(src, off)
	return &UnsupportedError{Line: l, Col: c, Offset: off, Construct: construct, Reason: reason}
}
