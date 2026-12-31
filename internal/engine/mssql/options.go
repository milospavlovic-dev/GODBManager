package mssql

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// setOption is a SET option of a session with its T-SQL.
type setOption struct {
	engine.Option
	set string // SET <set> <value>
}

func toggle(id, set, group string, on bool) setOption {
	def := "off"
	if on {
		def = "on"
	}
	return setOption{engine.Option{ID: id, Label: "SET " + set, Group: group, Default: def, Choices: []engine.Choice{{Value: "on", Label: "ON"}, {Value: "off", Label: "OFF"}}}, set}
}

func number(id, set, group, label, hint string, def, min, max int) setOption {
	return setOption{engine.Option{ID: id, Label: label, Group: group, Default: strconv.Itoa(def), Min: min, Max: max, Hint: hint}, set}
}

func choice(id, set, group string, def string, values ...string) setOption {
	o := setOption{engine.Option{ID: id, Label: "SET " + set, Group: group, Default: def}, set}
	for _, v := range values {
		o.Choices = append(o.Choices, engine.Choice{Value: v, Label: strings.ToUpper(v)})
	}
	return o
}

const maxInt = 2147483647

// setOptions are those of the SSMS dialog (Query Execution: General,
// Advanced, ANSI) with its defaults (ADR-0010). NOEXEC, PARSEONLY and
// SHOWPLAN_TEXT are not here: Parse and the plans do their work. The order
// matters: ANSI_WARNINGS ON can turn ARITHABORT on, so it goes first.
var setOptions = []setOption{
	number("rowcount", "ROWCOUNT", "General", "SET ROWCOUNT", "Stops every statement after this many rows, DELETE and UPDATE too. 0 is no limit.", 0, 0, maxInt),
	number("textsize", "TEXTSIZE", "General", "SET TEXTSIZE", "Bytes of a max value that are read.", maxInt, 0, maxInt),
	toggle("nocount", "NOCOUNT", "Advanced", false),
	toggle("concat-null", "CONCAT_NULL_YIELDS_NULL", "Advanced", true),
	toggle("ansi-warnings", "ANSI_WARNINGS", "ANSI", true),
	toggle("arithabort", "ARITHABORT", "Advanced", true),
	toggle("xact-abort", "XACT_ABORT", "Advanced", false),
	toggle("statistics-time", "STATISTICS TIME", "Advanced", false),
	toggle("statistics-io", "STATISTICS IO", "Advanced", false),
	choice("isolation", "TRANSACTION ISOLATION LEVEL", "Advanced", "read committed", "read uncommitted", "read committed", "repeatable read", "snapshot", "serializable"),
	choice("deadlock-priority", "DEADLOCK_PRIORITY", "Advanced", "normal", "low", "normal", "high"),
	number("lock-timeout", "LOCK_TIMEOUT", "Advanced", "SET LOCK_TIMEOUT", "Milliseconds. -1 waits without a limit.", -1, -1, maxInt),
	number("cost-limit", "QUERY_GOVERNOR_COST_LIMIT", "Advanced", "SET QUERY_GOVERNOR_COST_LIMIT", "Refuses queries with a higher estimated cost. 0 is no limit.", 0, 0, maxInt),
	toggle("quoted-identifier", "QUOTED_IDENTIFIER", "ANSI", true),
	toggle("ansi-null-dflt", "ANSI_NULL_DFLT_ON", "ANSI", true),
	toggle("implicit-transactions", "IMPLICIT_TRANSACTIONS", "ANSI", false),
	toggle("cursor-close", "CURSOR_CLOSE_ON_COMMIT", "ANSI", false),
	toggle("ansi-padding", "ANSI_PADDING", "ANSI", true),
	toggle("ansi-nulls", "ANSI_NULLS", "ANSI", true),
	toggle("numeric-roundabort", "NUMERIC_ROUNDABORT", "ANSI", false),
}

// optionPresets: application drivers leave ARITHABORT off, and get their
// own plan for the same query (ADR-0010 §2).
var optionPresets = []engine.OptionPreset{{Label: "Like an application", Hint: "ARITHABORT OFF, as most application drivers have it: the query gets the plan that the application gets.",
	Values: map[string]string{"arithabort": "off"}}}

func optionList() []engine.Option {
	out := make([]engine.Option, len(setOptions))
	for i, o := range setOptions {
		out[i] = o.Option
	}
	return out
}

// optionScript sets every option: to its value in values, or its default.
func optionScript(values map[string]string) (string, error) {
	var b strings.Builder
	known := 0
	for _, o := range setOptions {
		v, given := values[o.ID]
		if given {
			known++
		} else {
			v = o.Default
		}
		if len(o.Choices) > 0 {
			if !slices.ContainsFunc(o.Choices, func(c engine.Choice) bool { return c.Value == v }) {
				return "", fmt.Errorf("wrong value for %s", o.Label)
			}
		} else if n, err := strconv.Atoi(v); err != nil || n < o.Min || n > o.Max {
			return "", fmt.Errorf("%s must be a number from %d to %d", o.Label, o.Min, o.Max)
		} else {
			v = strconv.Itoa(n)
		}
		fmt.Fprintf(&b, "SET %s %s;\n", o.set, strings.ToUpper(v))
	}
	if known != len(values) {
		return "", fmt.Errorf("unknown query option")
	}
	return b.String(), nil
}

// SetOptions implements engine.OptionSetter.
func (s *session) SetOptions(ctx context.Context, values map[string]string) error {
	script, err := optionScript(values)
	if err != nil {
		return err
	}
	_, err = s.conn.ExecContext(ctx, script)
	if m, ok := sqlError(err); ok {
		return fmt.Errorf("%s (Microsoft SQL Server, Error: %d)", m.Text, m.Number)
	}
	return err
}
