package mssql

import (
	"regexp"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Messages of SET STATISTICS IO and TIME. The numbers are the same in every
// language of the server; the words are not, so names of the values are
// taken as they come.
const (
	msgStatTime     = 3612 // execution times of a statement
	msgStatCompile  = 3613 // parse and compile time
	msgStatIO       = 3615 // reads of one table
	msgStatSegments = 3642 // columnstore segments of one table
)

var (
	statNumber = regexp.MustCompile(`\d+`)
	// SQL Server makes temporary table names unique with underscores up to
	// 116 characters and a number.
	tempName = regexp.MustCompile(`^(#[^#].*?)_*[0-9A-F]{12}$`)
)

// statistics reads the numbers of such a message; nil for any other one.
func statistics(number int, text string) *engine.Statistics {
	switch number {
	case msgStatTime, msgStatCompile:
		n := statNumber.FindAllString(text, -1)
		if len(n) < 2 {
			return nil
		}
		s := &engine.Statistics{Kind: engine.StatTime}
		if number == msgStatCompile {
			s.Kind = engine.StatCompile
		}
		s.CPU, _ = strconv.ParseInt(n[len(n)-2], 10, 64)
		s.Elapsed, _ = strconv.ParseInt(n[len(n)-1], 10, 64)
		return s
	case msgStatIO, msgStatSegments:
		return ioStatistics(number, text)
	}
	return nil
}

// ioStatistics reads "Table 'Order'. Scan count 1, logical reads 3, ...".
func ioStatistics(number int, text string) *engine.Statistics {
	text = strings.TrimRight(text, " \r\n.。")
	// The name can have anything in it, the values have no full stop.
	at, after := strings.LastIndex(text, ". "), 2
	if i := strings.LastIndex(text, "。"); i > at {
		at, after = i, len("。")
	}
	if at < 0 {
		return nil
	}
	head, tail := strings.TrimSpace(text[:at]), text[at+after:]
	const quotes = `'"„“”«»「」‘’`
	_, name, _ := strings.Cut(head, " ") // Czech has no quotes
	if open := strings.IndexAny(head, quotes); open >= 0 {
		r := []rune(head[open:])
		if len(r) < 3 || !strings.ContainsRune(quotes, r[len(r)-1]) {
			return nil
		}
		name = strings.TrimSpace(string(r[1 : len(r)-1]))
	}
	if name == "" {
		return nil
	}
	if len(name) == 128 {
		if m := tempName.FindStringSubmatch(name); m != nil {
			name = m[1]
		}
	}
	s := &engine.Statistics{Kind: engine.StatIO, Table: name}
	// Every number belongs to the words before it, back to the separator
	// after the last number: Turkish has a word there, and Russian has commas
	// in the names.
	pos := 0
	for i, n := range statNumber.FindAllStringIndex(tail, -1) {
		label := tail[pos:n[0]]
		pos = n[1]
		if i > 0 {
			sep := strings.IndexAny(label, ",、，;")
			if sep < 0 {
				return nil
			}
			label = label[sep:]
		}
		label = strings.Trim(label, ",、，;:： \u00a0'\"\r\n")
		v, err := strconv.ParseInt(tail[n[0]:n[1]], 10, 64)
		if err != nil || label == "" {
			return nil
		}
		s.Values = append(s.Values, engine.StatisticsValue{Name: label, Value: v})
	}
	if len(s.Values) == 0 {
		return nil
	}
	if number == msgStatIO && len(s.Values) > 1 {
		s.Reads = s.Values[1].Value // scan count, logical reads, ... in every language
	}
	return s
}
