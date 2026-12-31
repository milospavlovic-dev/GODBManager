// Package tsql holds the T-SQL dialect tools: lexer and batch splitter now,
// the error-tolerant parser for IntelliSense later (ADR-0008). The package
// uses only the standard library so it also builds for GOOS=js GOARCH=wasm.
package tsql

import "unicode/utf8"

// Kind is a token kind.
type Kind uint8

const (
	Whitespace   Kind = iota // spaces, tabs and what else the server takes for one, see spaceAt (never a newline)
	Newline                  // \n, \r\n or \r
	LineComment              // -- to end of line (newline not included)
	BlockComment             // /* ... */, nested; may be unterminated at EOF
	String                   // '...' or N'...', '' escapes; may be unterminated
	QuotedIdent              // [...] with ]] escape, or "..." with "" escape
	Number                   // 12, 1.5, .5, 1e10, 0x1F
	Word                     // identifiers and keywords, @var, @@fn, #temp, ##temp
	Punct                    // operators and punctuation
)

var kindNames = [...]string{"Whitespace", "Newline", "LineComment", "BlockComment", "String", "QuotedIdent", "Number", "Word", "Punct"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "Kind(?)"
}

// Token is a slice of the source. Start and End are byte offsets; Line is
// the 1-based line where the token starts.
type Token struct {
	Kind       Kind
	Start, End int
	Line       int
}

// Text returns the token's source text.
func (t Token) Text(src string) string { return src[t.Start:t.End] }

// Lex splits src into tokens. It never fails: malformed input (an
// unterminated string or comment) becomes a token that runs to the end.
// Concatenating all token texts gives back src exactly.
func Lex(src string) []Token {
	l := lexer{src: src, line: 1, toks: make([]Token, 0, len(src)/3+8)}
	for l.pos < len(src) {
		l.next()
	}
	return l.toks
}

type lexer struct {
	src  string
	pos  int
	line int
	toks []Token
}

func (l *lexer) emit(k Kind, start, line int) {
	l.toks = append(l.toks, Token{Kind: k, Start: start, End: l.pos, Line: line})
}

func (l *lexer) peek(off int) byte {
	if l.pos+off < len(l.src) {
		return l.src[l.pos+off]
	}
	return 0
}

// advance moves one byte forward, counting lines inside multi-line tokens.
func (l *lexer) advance() {
	c := l.src[l.pos]
	l.pos++
	if c == '\n' || (c == '\r' && l.peek(0) != '\n') {
		l.line++
	}
}

func (l *lexer) next() {
	start, line := l.pos, l.line
	c := l.src[l.pos]
	switch {
	case spaceAt(l.src, l.pos) > 0:
		for l.pos < len(l.src) {
			n := spaceAt(l.src, l.pos)
			if n == 0 {
				break
			}
			l.pos += n
		}
		l.emit(Whitespace, start, line)
	case c == '\n' || c == '\r':
		if c == '\r' && l.peek(1) == '\n' {
			l.pos++
		}
		l.pos++
		l.line++
		l.emit(Newline, start, line)
	case c == '-' && l.peek(1) == '-':
		for l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
			l.pos++
		}
		l.emit(LineComment, start, line)
	case c == '/' && l.peek(1) == '*':
		l.blockComment()
		l.emit(BlockComment, start, line)
	case c == '\'':
		l.quoted('\'')
		l.emit(String, start, line)
	case (c == 'N' || c == 'n') && l.peek(1) == '\'':
		l.pos++
		l.quoted('\'')
		l.emit(String, start, line)
	case c == '[':
		l.quoted(']')
		l.emit(QuotedIdent, start, line)
	case c == '"':
		l.quoted('"')
		l.emit(QuotedIdent, start, line)
	case isDigit(c) || (c == '.' && isDigit(l.peek(1))):
		l.number()
		l.emit(Number, start, line)
	case isWordStart(c):
		l.pos++
		for l.pos < len(l.src) && isWordPart(l.src[l.pos]) && (l.src[l.pos] < 0x80 || spaceAt(l.src, l.pos) == 0) {
			l.pos++
		}
		l.emit(Word, start, line)
	default:
		l.punct()
		l.emit(Punct, start, line)
	}
}

// blockComment consumes a /* */ comment; T-SQL comments nest.
func (l *lexer) blockComment() {
	depth := 0
	for l.pos < len(l.src) {
		switch {
		case l.src[l.pos] == '/' && l.peek(1) == '*':
			depth++
			l.pos += 2
		case l.src[l.pos] == '*' && l.peek(1) == '/':
			depth--
			l.pos += 2
			if depth == 0 {
				return
			}
		default:
			l.advance()
		}
	}
}

// quoted consumes from the opening quote to the closing one; a doubled
// closing character is an escape.
func (l *lexer) quoted(closing byte) {
	l.pos++ // opening quote
	for l.pos < len(l.src) {
		if l.src[l.pos] == closing {
			if l.peek(1) == closing {
				l.pos += 2
				continue
			}
			l.pos++
			return
		}
		l.advance()
	}
}

func (l *lexer) number() {
	if l.src[l.pos] == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X') {
		l.pos += 2
		for l.pos < len(l.src) && isHex(l.src[l.pos]) {
			l.pos++
		}
		return
	}
	for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
		l.pos++
	}
	if l.peek(0) == '.' {
		l.pos++
		for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
			l.pos++
		}
	}
	if c := l.peek(0); c == 'e' || c == 'E' {
		off := 1
		if s := l.peek(1); s == '+' || s == '-' {
			off = 2
		}
		if isDigit(l.peek(off)) {
			l.pos += off
			for l.pos < len(l.src) && isDigit(l.src[l.pos]) {
				l.pos++
			}
		}
	}
}

var twoCharOps = []string{"<>", "!=", "<=", ">=", "!<", "!>", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "::"}

func (l *lexer) punct() {
	if l.pos+1 < len(l.src) {
		two := l.src[l.pos : l.pos+2]
		for _, op := range twoCharOps {
			if two == op {
				l.pos += 2
				return
			}
		}
	}
	// One byte, or one whole UTF-8 sequence for non-ASCII punctuation.
	l.pos++
	for l.pos < len(l.src) && l.src[l.pos]&0xC0 == 0x80 {
		l.pos++
	}
}

// spaceAt gives the length in bytes of the space at i, or 0. Text from a web
// page can have others than the usual one, and a DROP or a SET must be seen
// with them too. SQL Server was asked about each character: all control
// characters and these are spaces to it.
func spaceAt(s string, i int) int {
	switch c := s[i]; {
	case c == '\n' || c == '\r':
		return 0
	case c <= ' ':
		return 1
	case c < 0x80:
		return 0
	}
	if r, n := utf8.DecodeRuneInString(s[i:]); isWideSpace(r) {
		return n
	}
	return 0
}

func isWideSpace(r rune) bool {
	return r == 0x85 || r == 0xA0 || r == 0x1680 || r >= 0x2000 && r <= 0x200B || r == 0x2028 || r == 0x2029 || r == 0x202F || r == 0x205F || r == 0x3000
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isHex(c byte) bool   { return isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'f') }

// isWordStart accepts letters, _, @, # and any non-ASCII byte (T-SQL allows
// Unicode letters in identifiers).
func isWordStart(c byte) bool {
	return c|0x20 >= 'a' && c|0x20 <= 'z' || c == '_' || c == '@' || c == '#' || c >= 0x80
}

func isWordPart(c byte) bool { return isWordStart(c) || isDigit(c) || c == '$' }
