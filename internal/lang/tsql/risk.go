package tsql

import (
	"regexp"
	"sort"
	"strings"
)

// Risk is a statement that a user should think about before it runs on a
// production server.
type Risk struct {
	Line   int
	Text   string // the beginning of the statement
	Reason string
	Loss   bool // data can be lost for good
	// Database is the one the script has changed to with USE; empty for the
	// database it starts in.
	Database string
}

// Risks lists the dangerous statements of a script: DROP, TRUNCATE, ALTER,
// DELETE and UPDATE without WHERE, RESTORE, KILL and the like. Temporary
// tables and table variables do not count. A module that is only created is
// not run, so its body does not count either; what a procedure does when it
// is called cannot be seen here.
func Risks(src string) ([]Risk, error) {
	batches, err := Split(src)
	if err != nil {
		return nil, err
	}
	var out []Risk
	db := ""
	for _, b := range batches {
		out = append(out, batchRisks(b.Text, b.StartLine, 0, &db)...)
	}
	return out, nil
}

var moduleWords = []string{"PROCEDURE", "PROC", "FUNCTION", "TRIGGER", "VIEW"}

func batchRisks(src string, line, depth int, db *string) []Risk {
	s := buildScript(src, Lex(src), -1)
	n := len(s.toks)
	var out []Risk
	add := func(lo, hi int, loss bool, reason string) {
		end := len(src)
		if hi < n {
			end = s.toks[hi].start
		}
		at := s.toks[lo].start
		out = append(out, Risk{Line: line + strings.Count(src[:at], "\n"), Text: shorten(src[at:end]), Reason: reason, Loss: loss, Database: *db})
	}
	check := func(lo, hi int) (module bool) {
		word := func(i int, words ...string) bool { return i < hi && s.toks[i].is(words...) }
		switch t := &s.toks[lo]; {
		case t.is("USE"):
			if parts, _ := s.readName(lo+1, hi); len(parts) == 1 {
				*db = parts[0]
			}
		case t.is("CREATE"):
			i := lo + 1
			replace := word(i, "OR") && word(i+1, "ALTER")
			if replace {
				i += 2
			}
			if word(i, moduleWords...) {
				if replace {
					add(lo, hi, false, "Replaces the object if it exists.")
				}
				return true
			}
		case t.is("ALTER"):
			if lo > 0 && s.toks[lo-1].punct(",") { // GRANT SELECT, ALTER
				return false
			}
			if word(lo+1, moduleWords...) {
				add(lo, hi, false, "Changes the object.")
				return true
			}
			if word(lo+1, "TABLE") {
				if parts, _ := s.readName(lo+2, hi); isTemp(parts) {
					return false
				}
				for i := lo + 2; i < hi; i++ {
					if word(i, "DROP") && word(i+1, "COLUMN") {
						add(lo, hi, true, "Deletes a column with its data.")
						return false
					}
				}
			}
			add(lo, hi, false, "Changes the object.")
		case t.is("DROP"):
			if word(lo+1, "COLUMN") {
				add(lo, hi, true, "Deletes a column with its data.")
				return false
			}
			if word(lo+1, "CONSTRAINT", "MEMBER", "PERIOD") {
				return false // the next line of an ALTER, which is on the list
			}
			if !s.dropsOnlyTemp(lo+1, hi) {
				add(lo, hi, true, "Deletes the object.")
			}
		case t.is("TRUNCATE"):
			if parts, _ := s.readName(lo+2, hi); !isTemp(parts) {
				add(lo, hi, true, "Deletes all rows of the table.")
			}
		case t.is("DELETE", "UPDATE"):
			if word(lo+1, "STATISTICS") || s.changesTemp(lo, hi) {
				return false
			}
			where, join, top := false, false, word(lo+1, "TOP")
			for i := lo; i < hi; {
				where = where || word(i, "WHERE")
				join = join || word(i, "JOIN", "APPLY")
				if s.toks[i].punct("(") {
					i = s.groupEnd(i)
				} else {
					i++
				}
			}
			did := map[bool]string{true: "Deletes", false: "Changes"}[t.is("DELETE")]
			switch {
			case where:
			case join:
				add(lo, hi, false, did+" rows without WHERE; only a JOIN limits them.")
			case top:
				add(lo, hi, false, did+" rows without WHERE; only TOP limits them.")
			default:
				add(lo, hi, true, did+" all rows of the table: there is no WHERE.")
			}
		case t.is("MERGE"):
			// ON limits the other branches, as a JOIN does. This one takes
			// every row the source does not have.
			i := lo + 1
			if word(i, "TOP") {
				i = s.groupEnd(i + 1)
			}
			if word(i, "INTO") {
				i++
			}
			if parts, _ := s.readName(i, hi); isTemp(parts) {
				return false
			}
			for ; i < hi; i++ {
				if word(i, "BY") && word(i+1, "SOURCE") && word(i+2, "THEN") {
					did := map[bool]string{true: "Deletes", false: "Changes"}[word(i+3, "DELETE")]
					add(lo, hi, did == "Deletes", did+" all rows of the table that the source does not have.")
				}
			}
		case t.is("RESTORE"):
			if word(lo+1, "DATABASE", "LOG") {
				add(lo, hi, true, "Overwrites a database.")
			}
		case t.is("SHUTDOWN"):
			add(lo, hi, true, "Stops the server.")
		case t.is("KILL"):
			add(lo, hi, false, "Ends a session; its open transaction is rolled back.")
		case t.is("RECONFIGURE"):
			add(lo, hi, false, "Changes the settings of the server.")
		case t.is("DENY", "REVOKE"):
			add(lo, hi, false, "Takes rights away.")
		case t.is("DBCC"):
			for i := lo + 1; i < hi; i++ {
				switch {
				case word(i, "REPAIR_ALLOW_DATA_LOSS"):
					add(lo, hi, true, "The repair can delete data.")
					return false
				case i == lo+1 && word(i, "SHRINKDATABASE", "SHRINKFILE"):
					add(lo, hi, false, "Shrinks the files and fragments the indexes.")
					return false
				case i == lo+1 && word(i, "FREEPROCCACHE", "DROPCLEANBUFFERS", "FREESYSTEMCACHE"):
					add(lo, hi, false, "Empties a cache of the server; queries will be slower for a while.")
					return false
				}
			}
		case t.is("EXEC", "EXECUTE"):
			// SQL in a string, when it is written here.
			if depth > 2 || !(lo+1 < hi && s.toks[lo+1].punct("(")) && !s.callsExecuteSQL(lo+1, hi) {
				return false
			}
			inner := *db // USE in a string lasts as long as the string
			for i := lo + 1; i < hi; i++ {
				if s.toks[i].kind == String {
					at := line + strings.Count(src[:s.toks[i].start], "\n")
					out = append(out, batchRisks(unquoteString(s.toks[i].text), at, depth+1, &inner)...)
				}
			}
		}
		return false
	}
	module := false
	s.statements(0, n, func(lo, hi int) bool {
		if lo < hi {
			module = check(lo, hi)
		}
		return !module
	})
	// SHUTDOWN does not begin a statement for the analyzer.
	for i := 1; i < n && !module; i++ {
		if t := &s.toks[i]; t.first && t.is("SHUTDOWN") && !s.toks[i-1].punct(";") {
			add(i, i+1, true, "Stops the server.")
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

// isTemp: #t, tempdb..#t and @t live only as long as the session.
func isTemp(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	name := parts[len(parts)-1]
	return strings.HasPrefix(name, "#") || strings.HasPrefix(name, "@")
}

// dropsOnlyTemp reads the names of DROP TABLE #a, #b or DROP INDEX i ON #t.
func (s *script) dropsOnlyTemp(i, hi int) bool {
	index := i < hi && s.toks[i].is("INDEX")
	for i++; i < hi && s.toks[i].is("IF", "EXISTS"); i++ {
	}
	if index {
		for ; i < hi && !s.toks[i].is("ON"); i++ {
		}
		parts, _ := s.readName(i+1, hi)
		return isTemp(parts)
	}
	for {
		parts, next := s.readName(i, hi)
		if !isTemp(parts) {
			return false
		}
		if next >= hi || !s.toks[next].punct(",") {
			return true
		}
		i = next + 1
	}
}

// changesTemp reports whether the target of an UPDATE or DELETE is a
// temporary table, by its name or by its alias in FROM.
func (s *script) changesTemp(lo, hi int) bool {
	i := lo + 1
	if i < hi && s.toks[i].is("TOP") {
		i++
		if i < hi && s.toks[i].punct("(") {
			i = s.groupEnd(i)
		} else {
			i++
		}
		if i < hi && s.toks[i].is("PERCENT") {
			i++
		}
	}
	if i < hi && s.toks[i].is("FROM") {
		i++
	}
	parts, next := s.readName(i, hi)
	if isTemp(parts) || len(parts) != 1 {
		return isTemp(parts)
	}
	for _, x := range s.sourcesOf(lo, hi, -1).sources {
		if x.pos >= next && x.alias != "" && strings.EqualFold(x.alias, parts[0]) {
			return isTemp(x.parts)
		}
	}
	return false
}

func (s *script) callsExecuteSQL(i, hi int) bool {
	parts, _ := s.readName(i, hi)
	return len(parts) > 0 && strings.EqualFold(parts[len(parts)-1], "sp_executesql")
}

// unquoteString gives the text of 'it”s' or N'...'.
func unquoteString(s string) string {
	s = strings.TrimLeft(s, "Nn")
	s = strings.TrimSuffix(strings.TrimPrefix(s, "'"), "'")
	return strings.ReplaceAll(s, "''", "'")
}

var blanks = regexp.MustCompile(`\s+`)

func shorten(s string) string {
	s = strings.TrimSpace(blanks.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > 120 {
		s = string(r[:119]) + "…"
	}
	return s
}
