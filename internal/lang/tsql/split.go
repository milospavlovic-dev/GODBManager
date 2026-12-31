package tsql

import (
	"fmt"
	"strconv"
	"strings"
)

// Batch is one part of a script between GO separators.
type Batch struct {
	Text      string
	StartLine int // 1-based script line of the batch's first line
	Repeat    int // GO n runs the batch n times; 1 without a count
}

// SplitError reports a malformed GO line.
type SplitError struct {
	Line int
	Msg  string
}

func (e *SplitError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Msg) }

// maxRepeat bounds GO n so a typo cannot start a near-endless loop.
const maxRepeat = 1_000_000

// Split cuts a script into batches at GO lines, like SSMS: GO must be alone
// on its line (case-insensitive), optionally followed by a repeat count and a
// -- comment. GO inside strings and comments does not count. Batches with
// nothing but whitespace and comments are dropped.
func Split(src string) ([]Batch, error) {
	toks := Lex(src)
	var out []Batch
	batchStart, batchLine, batchTok := 0, 1, 0
	lineStart := 0 // index in toks of the first token of the current line

	flush := func(end, endTok, repeat int) {
		if !onlyTrivia(toks[batchTok:endTok]) {
			out = append(out, Batch{Text: src[batchStart:end], StartLine: batchLine, Repeat: repeat})
		}
	}

	for i := 0; i <= len(toks); i++ {
		if i < len(toks) && toks[i].Kind != Newline {
			continue
		}
		// toks[lineStart:i] is one line (multi-line tokens belong to the
		// line where they start).
		repeat, isGo, err := goLine(toks[lineStart:i], src)
		if err != nil {
			return nil, err
		}
		if isGo {
			goStart := len(src)
			if lineStart < len(toks) {
				goStart = toks[lineStart].Start
			}
			flush(goStart, lineStart, repeat)
			batchTok = min(i+1, len(toks))
			if i < len(toks) {
				batchStart = toks[i].End
				batchLine = toks[i].Line + 1
			} else {
				batchStart = len(src)
			}
		}
		lineStart = i + 1
	}
	flush(len(src), len(toks), 1)
	return out, nil
}

// goLine reports whether a line's tokens form a GO separator.
func goLine(line []Token, src string) (repeat int, isGo bool, err error) {
	// Most lines are not GO; say so without allocating.
	for _, t := range line {
		if t.Kind == Whitespace {
			continue
		}
		if t.Kind != Word || t.End-t.Start != 2 {
			return 0, false, nil
		}
		break
	}
	var sig []Token
	for _, t := range line {
		if t.Kind != Whitespace {
			sig = append(sig, t)
		}
	}
	if n := len(sig); n > 0 && sig[n-1].Kind == LineComment {
		sig = sig[:n-1]
	}
	if len(sig) == 0 || sig[0].Kind != Word || !strings.EqualFold(sig[0].Text(src), "GO") {
		return 0, false, nil
	}
	switch {
	case len(sig) == 1:
		return 1, true, nil
	case len(sig) == 2 && sig[1].Kind == Number:
		n, convErr := strconv.Atoi(sig[1].Text(src))
		if convErr != nil || n < 1 || n > maxRepeat {
			return 0, false, &SplitError{Line: sig[0].Line, Msg: fmt.Sprintf("GO count must be between 1 and %d", maxRepeat)}
		}
		return n, true, nil
	}
	// "GO" followed by something else is not a separator (e.g. a column or
	// label named go); the server will report it if it is invalid.
	return 0, false, nil
}

func onlyTrivia(toks []Token) bool {
	for _, t := range toks {
		switch t.Kind {
		case Whitespace, Newline, LineComment, BlockComment:
		default:
			return false
		}
	}
	return true
}
