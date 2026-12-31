package mssql

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

// The chain of backups for a restore: a full one, the last differential one
// on it, and the logs after that, each going on where the one before ended.

// restoreSet is a backup set as msdb or RESTORE HEADERONLY has it.
type restoreSet struct {
	engine.BackupSet
	devices             []string
	position            int
	first, last         string // log sequence numbers
	base                string // of a differential: the GUID of its full backup
	firstFork, lastFork string // a restore starts a new fork of the log
	forkPoint           string // where, when they differ
	checksums           bool
	version             int // major version of the server that made it
}

// lsnLess compares numbers of up to 25 digits.
func lsnLess(a, b string) bool {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func lsnCompare(a, b string) int {
	switch {
	case lsnLess(a, b):
		return -1
	case lsnLess(b, a):
		return 1
	}
	return 0
}

// reaches is the time a restore that ends with this set gets to. A log
// backup has what was committed before it began.
func (s *restoreSet) reaches() string {
	if s.Type == engine.BackupLog {
		return s.Start
	}
	return s.Finish
}

// follows says that s can be restored right after p.
func (s *restoreSet) follows(p *restoreSet) bool {
	return p != s && s.firstFork == p.lastFork && p.Start <= s.Start &&
		!lsnLess(p.last, s.first) && !lsnLess(s.last, p.last) &&
		// What p has from after the fork is not in s.
		(s.firstFork == s.lastFork || s.forkPoint == "" || !lsnLess(s.forkPoint, p.last))
}

// chains looks for the backups that one of them needs. It goes back from the
// end: after a restore to an earlier time the log has two ways forward, but
// always only one back.
type chains struct {
	fulls, diffs, logs []*restoreSet // the newest first
	until              string        // the full and differential ones must have ended by then
	dead               map[*restoreSet]bool
}

func (c *chains) base(ok func(*restoreSet) bool) []*restoreSet {
	full := func(ok func(*restoreSet) bool) *restoreSet {
		for _, f := range c.fulls {
			if f.Finish <= c.until && ok(f) {
				return f
			}
		}
		return nil
	}
	f := full(ok)
	for _, d := range c.diffs {
		if f != nil && d.Finish <= f.Finish {
			break
		}
		if d.Finish > c.until || !ok(d) {
			continue
		}
		if b := full(func(b *restoreSet) bool { return b.ID == d.base }); b != nil {
			return []*restoreSet{b, d}
		}
	}
	if f != nil {
		return []*restoreSet{f}
	}
	return nil
}

// to is the shortest chain that ends with s, or nil.
func (c *chains) to(s *restoreSet) []*restoreSet {
	if s.Type != engine.BackupLog {
		return c.base(func(b *restoreSet) bool { return b == s })
	}
	logs := []*restoreSet{s}
	for at := s; !c.dead[at]; {
		if b := c.base(at.follows); b != nil {
			slices.Reverse(logs)
			return append(b, logs...)
		}
		var before *restoreSet
		for _, l := range c.logs {
			// One that begins earlier: a log in which nothing happened has
			// the same numbers at both ends.
			if at.follows(l) && !slices.Contains(logs, l) && (before == nil || lsnLess(l.first, before.first)) {
				before = l
			}
		}
		if before == nil {
			break
		}
		at = before
		logs = append(logs, at)
	}
	for _, l := range logs {
		c.dead[l] = true
	}
	return nil
}

// restoreChain finds the backups for a restore.
func restoreChain(sets []*restoreSet, to, at, id string) ([]*restoreSet, error) {
	c := &chains{until: "9999", dead: map[*restoreSet]bool{}}
	var target *restoreSet
	var good []*restoreSet
	for _, s := range sets {
		if s.ID == id && to == engine.RestoreSet {
			target = s
		}
		if s.Problem == "" {
			good = append(good, s)
		}
	}
	// Times are in seconds, and two backups can be made in one.
	slices.SortStableFunc(good, func(a, b *restoreSet) int {
		return cmp.Or(strings.Compare(b.Finish, a.Finish), lsnCompare(b.last, a.last), lsnCompare(b.first, a.first))
	})
	for _, s := range good {
		switch s.Type {
		case engine.BackupFull:
			c.fulls = append(c.fulls, s)
		case engine.BackupDiff:
			c.diffs = append(c.diffs, s)
		case engine.BackupLog:
			c.logs = append(c.logs, s)
		}
	}
	if len(c.fulls) == 0 {
		return nil, errors.New("There is no full backup that can be used.")
	}
	newest := func(before string) []*restoreSet {
		for _, s := range good {
			if s.reaches() < before {
				if x := c.to(s); x != nil {
					return x
				}
			}
		}
		return nil
	}
	switch to {
	case engine.RestoreSet:
		if target == nil {
			return nil, errors.New("Choose the backup.")
		}
		if target.Problem != "" {
			return nil, errors.New("This backup cannot be used: " + target.Problem + ".")
		}
		if x := c.to(target); x != nil {
			return x, nil
		}
		return nil, errors.New("The backups before this one, which it needs, are not all there.")
	case engine.RestoreLatest:
		if x := newest("9999"); x != nil {
			return x, nil
		}
		return nil, errors.New("There is no full backup that can be used.")
	case engine.RestoreTime:
		c.until = at
		for _, s := range good {
			if s.Type != engine.BackupLog && s.Finish == at {
				if x := c.to(s); x != nil {
					return x, nil
				}
			}
		}
		// The first log that goes up to that time.
		for i := len(c.logs) - 1; i >= 0; i-- {
			if c.logs[i].Start >= at {
				if x := c.to(c.logs[i]); x != nil {
					return x, nil
				}
			}
		}
		if x := newest(at); x != nil {
			return nil, fmt.Errorf("The backups do not go up to %s. From the last full backup before it, they go up to %s.", at, x[len(x)-1].reaches())
		}
		return nil, fmt.Errorf("There is no full backup from before %s that can be used.", at)
	}
	return nil, errors.New("Choose to what time to restore.")
}
