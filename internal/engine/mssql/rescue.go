package mssql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

// A forced failover, for when the primary is gone, and the way back for the
// old primary (ADR-0024). It comes back as a primary too, and takes changes.

const (
	foLower = "lower"
	foSave  = "save"
)

// lsnBehind compares two log positions, written as whole numbers.
func lsnBehind(a, b string) bool { return len(a) < len(b) || len(a) == len(b) && a < b }

func ownCopies(g *engine.AvailabilityGroup, name string) []engine.AvailabilityDatabase {
	var out []engine.AvailabilityDatabase
	for _, d := range g.Copies {
		if strings.EqualFold(d.Replica, name) {
			out = append(out, d)
		}
	}
	return out
}

func forcePlan(views map[string]*engine.AvailabilityGroup, silent map[string]error, target string) (*engine.FailoverPlan, error) {
	if now, _ := agPrimaries(views); now != "" {
		return nil, fmt.Errorf("%s is the primary and answers. Use the failover without loss of data. If no server is ready for it, first make one synchronous and wait until it has caught up.", now)
	}
	names := slices.Sorted(maps.Keys(views))
	if len(names) == 0 {
		return nil, errors.New("No server of the group answers.")
	}
	g := views[names[0]]
	if g.Cluster == "external" {
		return nil, errors.New("Pacemaker manages this group and chooses the new primary by itself. If it does not, see why with: sudo pcs status")
	}
	old := ""
	best := map[string]string{} // the furthest log of each database
	for _, n := range names {
		old = cmpText(old, views[n].Primary)
		for _, d := range ownCopies(views[n], n) {
			if lsnBehind(best[d.Database], d.LSN) {
				best[d.Database] = d.LSN
			}
		}
	}
	p := &engine.FailoverPlan{Primary: old, Targets: []engine.FailoverTarget{}, Steps: []engine.FailoverStep{}, Warnings: []string{}}
	fresh := func(n string) (behind []string, commit string) {
		for _, d := range ownCopies(views[n], n) {
			if lsnBehind(d.LSN, best[d.Database]) {
				behind = append(behind, d.Database)
			}
			commit = max(commit, d.Commit)
		}
		return behind, commit
	}
	for _, n := range names {
		why := ""
		for _, r := range views[n].Replicas {
			if strings.EqualFold(r.Name, n) && r.Connected && views[n].Role == "secondary" {
				why = "it still has a connection to the primary. When a server goes down, the others notice it after about 10 seconds"
			}
		}
		copies := ownCopies(views[n], n)
		for _, d := range copies {
			if why == "" && !d.Joined {
				why = d.Database + " has not joined the group on it"
			}
		}
		if len(copies) == 0 {
			why = "it has no databases of the group"
		}
		behind, commit := fresh(n)
		note := "has the most data"
		if len(behind) > 0 {
			note = "is behind another server in " + strings.Join(behind, ", ")
		}
		if commit != "" {
			note += ", last commit " + commit
		}
		p.Targets = append(p.Targets, engine.FailoverTarget{Name: n, Why: why, Note: note})
	}
	// The freshest first: the dialog offers it.
	slices.SortStableFunc(p.Targets, func(a, b engine.FailoverTarget) int {
		x, _ := fresh(a.Name)
		y, _ := fresh(b.Name)
		return len(x) - len(y)
	})
	if target == "" {
		return p, nil
	}
	i := slices.IndexFunc(p.Targets, func(t engine.FailoverTarget) bool { return t.Name == target })
	if i < 0 {
		return nil, fmt.Errorf("%s does not answer, or is not in this group.", target)
	}
	if why := p.Targets[i].Why; why != "" {
		return nil, fmt.Errorf("%s cannot take over: %s.", target, why)
	}
	step := func(kind, server, text string, sql ...string) {
		p.Steps = append(p.Steps, engine.FailoverStep{Kind: kind, Server: server, Text: text, SQL: sql})
	}
	tv := views[target]
	step(foPromote, target, "Take over as the primary, with the data it has", agSQL(tv.Name, "FORCE_FAILOVER_ALLOW_DATA_LOSS"))
	syncs := 0
	for _, r := range tv.Replicas {
		// The group can have a name in other letters than the server itself.
		if r.Sync && !strings.EqualFold(r.Name, target) && slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, r.Name) }) {
			syncs++
		}
	}
	if tv.Required > syncs {
		step(foLower, target, "Let commits wait only for the synchronous secondaries that are left", requiredSQL(tv.Name, syncs))
		p.Warnings = append(p.Warnings, fmt.Sprintf("Commits waited for %d synchronized secondaries. Set that again when the group is whole.", tv.Required))
	}
	var dbs, paused []string
	for _, d := range ownCopies(tv, target) {
		sql := "ALTER DATABASE " + quoteName(d.Database) + " SET HADR RESUME"
		dbs = append(dbs, sql)
		if d.Suspended {
			paused = append(paused, sql)
		}
	}
	if len(paused) > 0 {
		step(foUnwait, target, "Go on with the databases that were paused on it", paused...)
	}
	for _, n := range names {
		// A cluster of Windows tells the others itself, and SQL Server refuses
		// the command there.
		if n != target && tv.Cluster == "none" {
			step(foDemote, n, "Follow the new primary", agSQL(tv.Name, "SET (ROLE = SECONDARY)"))
		}
	}
	for _, n := range names {
		if n != target {
			step(foResume, n, "Go on receiving changes, once SQL Server has paused the databases", dbs...)
		}
	}
	oldName := cmpText(old, "the old primary")
	p.Warnings = append(p.Warnings, fmt.Sprintf("Data can be lost: whatever %s committed and did not send to %s.", oldName, target))
	if behind, _ := fresh(target); len(behind) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Another server has more data than %s in: %s. That part is lost too.", target, strings.Join(behind, ", ")))
	}
	asked := false
	for n := range silent {
		asked = asked || strings.EqualFold(n, old)
	}
	if !asked {
		p.Warnings = append(p.Warnings, fmt.Sprintf("There is no connection to %s here, so GODBManager cannot see whether it is really down. Make sure of it first.", oldName))
	}
	if tv.Cluster == "none" {
		p.Warnings = append(p.Warnings, fmt.Sprintf("When %s comes back, it will be a primary too and take changes. Keep applications away from it, and use Rejoin on the dashboard.", oldName),
			"Without a cluster nothing sends the applications to the new primary: change their connection strings, or the DNS name they use.")
	}
	p.Script = agScript(p, fmt.Sprintf("Forced failover of %s to %s. Data can be lost.", oneLine(tv.Name), oneLine(target)))
	return p, nil
}

func agScript(p *engine.FailoverPlan, title string) string {
	var w strings.Builder
	fmt.Fprintf(&w, "-- %s Each part runs on its own server.\n", title)
	for i, s := range p.Steps {
		fmt.Fprintf(&w, "\n-- %d. On %s: %s.\n%s;\n", i+1, oneLine(s.Server), s.Text, strings.Join(s.SQL, ";\n"))
	}
	return w.String()
}

// ForcePlan implements engine.AvailabilityRescuer.
func (s *server) ForcePlan(ctx context.Context, group, id, target string, servers map[string]engine.Server) (*engine.FailoverPlan, error) {
	views, silent := agViews(ctx, group, id, servers)
	return forcePlan(views, silent, target)
}

func planIsSame(p *engine.FailoverPlan, script, confirm, name string) error {
	if p.Script != script {
		return errors.New("The group has changed, and the steps with it. Look at them again.")
	}
	if !strings.EqualFold(strings.TrimSpace(confirm), name) {
		return fmt.Errorf("Type %s to go on.", name)
	}
	return nil
}

// Force implements engine.AvailabilityRescuer.
func (s *server) Force(ctx context.Context, group, id, target, script, confirm string, servers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	views, silent := agViews(ctx, group, id, servers)
	p, err := forcePlan(views, silent, target)
	if err != nil {
		return nil, err
	}
	if err := planIsSame(p, script, confirm, target); err != nil || target == "" {
		return nil, cmpError(err, errors.New("Choose the new primary."))
	}
	to := servers[target].(*server)
	return agSteps(ctx, group, target, p, servers, progress, func(st engine.FailoverStep) error {
		if err := to.agExec(ctx, st.SQL[0]); err != nil && !to.becomes(ctx, group, "primary", 5*time.Second) {
			return fmt.Errorf("%w\n%s did not take over. See on the dashboard which role each server has.", err, target)
		}
		return nil
	})
}

func cmpError(err, other error) error {
	if err == nil {
		return other
	}
	return err
}

// agSteps does the steps of a rescue. must does those that decide whether to
// go on; what fails after them is left for the user.
func agSteps(ctx context.Context, group, primary string, p *engine.FailoverPlan, servers map[string]engine.Server, progress func(done, total int), must func(engine.FailoverStep) error) (*engine.FailoverResult, error) {
	out := &engine.FailoverResult{Primary: primary, Left: []string{}, Failed: []int{}}
	to := servers[primary].(*server)
	for i, st := range p.Steps {
		progress(i, len(p.Steps))
		on := servers[st.Server].(*server)
		var err error
		switch st.Kind {
		case foPromote, foSave, foOffline:
			if err := must(st); err != nil {
				return nil, err
			}
		case foResume:
			err = to.follow(ctx, group, st.Server, on, 45*time.Second)
		default:
			for _, sql := range st.SQL {
				if e := on.agRetry(ctx, sql, agRetryFor); e != nil {
					err = e
				}
			}
		}
		if err != nil {
			out.Failed = append(out.Failed, i)
			out.Left = append(out.Left, fmt.Sprintf("On %s: %s\n%s", st.Server, err, strings.Join(st.SQL, ";\n")))
		}
	}
	progress(len(p.Steps), len(p.Steps))
	return out, nil
}

// saveName is a file name for the copy of a database. The number is that of
// the last failover the server knows, so each has its own files.
func saveName(db string, seq int64) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, db)
	return fmt.Sprintf("%s_before_rejoin_%d.bak", safe, seq)
}

func rejoinPlan(views map[string]*engine.AvailabilityGroup, old string, save bool) (*engine.FailoverPlan, string, error) {
	now, left := agPrimaries(views)
	if now == "" || left == "" || views[now].Seq == views[left].Seq {
		return nil, "", errors.New("There are no two primaries now, or it cannot be said which of them is the new one.")
	}
	if left != old {
		return nil, "", fmt.Errorf("The server to rejoin is %s: %s took over after it.", left, now)
	}
	v := views[old]
	if v.Cluster != "none" {
		return nil, "", errors.New("This group has a cluster, which decides the roles. Look at the state of the cluster.")
	}
	p := &engine.FailoverPlan{Primary: now, Targets: []engine.FailoverTarget{}, Steps: []engine.FailoverStep{}, Warnings: []string{}}
	step := func(kind, text string, sql ...string) {
		p.Steps = append(p.Steps, engine.FailoverStep{Kind: kind, Server: old, Text: text, SQL: sql})
	}
	var copies, resume []string
	files := map[string]bool{}
	for i, d := range ownCopies(v, old) {
		file := saveName(d.Database, v.Seq)
		if files[strings.ToLower(file)] { // two names that differ only in signs
			file = fmt.Sprintf("%d_%s", i, file)
		}
		files[strings.ToLower(file)] = true
		copies = append(copies, "BACKUP DATABASE "+quoteName(d.Database)+" TO DISK = "+nstr(file)+" WITH COPY_ONLY, INIT, CHECKSUM")
		resume = append(resume, "ALTER DATABASE "+quoteName(d.Database)+" SET HADR RESUME")
	}
	if save && len(copies) > 0 {
		step(foSave, "Save its databases to the default backup folder", copies...)
	} else {
		p.Warnings = append(p.Warnings, "No copy is made: what is only on this server cannot be brought back.")
	}
	step(foOffline, "Stop being a primary", agSQL(v.Name, "OFFLINE"))
	step(foDemote, "Follow the new primary", agSQL(v.Name, "SET (ROLE = SECONDARY)"))
	step(foResume, "Take the data of the new primary. Its own changes since the failover are undone", resume...)
	p.Warnings = append(p.Warnings, fmt.Sprintf("Everything that was committed only on %s is lost from the group: what it did not send before it went down, and what it took after it came back.", old))
	p.Script = agScript(p, fmt.Sprintf("Rejoin of %s to %s, with %s as the primary.", oneLine(old), oneLine(v.Name), oneLine(now)))
	return p, now, nil
}

// RejoinPlan implements engine.AvailabilityRescuer.
func (s *server) RejoinPlan(ctx context.Context, group, id, old string, save bool, servers map[string]engine.Server) (*engine.FailoverPlan, error) {
	views, _ := agViews(ctx, group, id, servers)
	p, _, err := rejoinPlan(views, old, save)
	return p, err
}

// Rejoin implements engine.AvailabilityRescuer.
func (s *server) Rejoin(ctx context.Context, group, id, old string, save bool, script, confirm string, servers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	views, _ := agViews(ctx, group, id, servers)
	p, now, err := rejoinPlan(views, old, save)
	if err != nil {
		return nil, err
	}
	if err := planIsSame(p, script, confirm, old); err != nil {
		return nil, err
	}
	on := servers[old].(*server)
	return agSteps(ctx, group, now, p, servers, progress, func(st engine.FailoverStep) error {
		for _, sql := range st.SQL {
			if err := on.agExec(ctx, sql); err != nil {
				if role, e := on.agRole(ctx, group); st.Kind == foOffline && e == nil && role != "primary" {
					continue // the answer was lost, not the command
				}
				return fmt.Errorf("%w\nNothing has changed: %s is still a primary too.", err, old)
			}
		}
		return nil
	})
}

// Ping implements engine.Pinger.
func (s *server) Ping(ctx context.Context) error {
	var one int
	return s.meta.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}
