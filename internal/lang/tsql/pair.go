package tsql

import "sort"

// Pair is a parenthesis, BEGIN or CASE with what ends it. At and Other are
// ranges in the text; At is the one at the cursor. Alone: a closing
// parenthesis or an END has no beginning, and only At is set.
type Pair struct {
	At, Other [2]int
	Alone     bool
}

// PairAt finds the pair of what is at byte offset pos. What ends there
// comes before what begins there. Words in comments and strings do not
// count, nor does another batch.
func PairAt(src string, pos int) (Pair, bool) {
	toks := Lex(src)
	lo, hi := batchAround(src, toks, pos)
	s := buildScript(src, toks[lo:hi], -1)
	end := func(i int) int { return s.toks[i].start + len(s.toks[i].text) }
	n := sort.Search(len(s.toks), func(i int) bool { return end(i) >= pos })
	for i := n; i < len(s.toks) && s.toks[i].start <= pos; i++ {
		group := s.pairGroup(i)
		if group == 0 {
			continue
		}
		other := s.partner(i, group)
		p := Pair{At: [2]int{s.toks[i].start, end(i)}}
		if other < 0 {
			p.Alone = group < 0
			return p, p.Alone // an open one may still be in the writing
		}
		p.Other = [2]int{s.toks[other].start, end(other)}
		return p, true
	}
	return Pair{}, false
}

// Groups of pairs: positive for the beginning, negative for the end.
const (
	pairParen = 1
	pairBlock = 2 // BEGIN and CASE, both with END
)

func (s *script) pairGroup(i int) int {
	t := &s.toks[i]
	if t.punct("(") {
		return pairParen
	}
	if t.punct(")") {
		return -pairParen
	}
	if i > 0 && s.toks[i-1].punct(".") {
		return 0
	}
	next := &tok{}
	if i+1 < len(s.toks) {
		next = &s.toks[i+1]
	}
	switch {
	case t.is("CASE"):
		return pairBlock
	case t.is("BEGIN") && !next.is("TRAN", "TRANSACTION", "DISTRIBUTED", "DIALOG", "CONVERSATION"):
		return pairBlock
	case t.is("END") && !next.is("CONVERSATION"):
		return -pairBlock
	}
	return 0
}

func (s *script) partner(i, group int) int {
	step := 1
	if group < 0 {
		step = -1
	}
	depth := 0
	for k := i; k >= 0 && k < len(s.toks); k += step {
		switch s.pairGroup(k) {
		case group:
			depth++
		case -group:
			if depth--; depth == 0 {
				return k
			}
		}
	}
	return -1
}
