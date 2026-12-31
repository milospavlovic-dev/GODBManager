package mssql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

const (
	agdDrop = "drop"
	agdPeer = "peer"
	agdCopy = "copy"
)

// agOnPrimary says why a change has to be made on another server.
func agOnPrimary(g *engine.AvailabilityGroup) error {
	switch {
	case g.Role == "primary":
		return nil
	case g.Role == "secondary" && g.Primary != "":
		return fmt.Errorf("%s is a secondary. The group is changed on %s, the primary. Connect to it in Object Explorer first, as sysadmin.", g.Server, g.Primary)
	}
	return fmt.Errorf("%s is not the primary of this group now.", g.Server)
}

// agDropCopy deletes a database only as a secondary is left with it: it is
// RESTORING and in no group. One that can be used is never touched.
func agDropCopy(db string) string {
	return fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.databases WHERE name = %s AND state = 1 AND replica_id IS NULL) DROP DATABASE %s", nstr(db), quoteName(db))
}

func agDeletePlan(g *engine.AvailabilityGroup, listeners []string, copies bool, connected func(string) bool) (*engine.FailoverPlan, error) {
	if err := agOnPrimary(g); err != nil {
		return nil, err
	}
	if g.Cluster == "external" {
		return nil, errors.New("Pacemaker manages this group. Delete its resource with the tools of the cluster first (sudo pcs resource delete), then the group.")
	}
	p := &engine.FailoverPlan{Primary: g.Server, Targets: []engine.FailoverTarget{}, Steps: []engine.FailoverStep{}, Warnings: []string{}}
	step := func(kind, server, text string, sql ...string) {
		p.Steps = append(p.Steps, engine.FailoverStep{Kind: kind, Server: server, Text: text, SQL: sql})
	}
	step(agdDrop, g.Server, "Delete the group. Its databases stay here and can be used", "DROP AVAILABILITY GROUP "+quoteName(g.Name))
	var dbs []string
	for _, d := range g.Copies {
		if !slices.Contains(dbs, d.Database) {
			dbs = append(dbs, d.Database)
		}
	}
	away := []string{}
	for _, r := range g.Replicas {
		if strings.EqualFold(r.Name, g.Server) {
			continue
		}
		if !connected(r.Name) {
			away = append(away, r.Name)
			continue
		}
		if g.Cluster != "wsfc" {
			// Without a cluster nobody tells the others.
			step(agdPeer, r.Name, "Delete the group here too", fmt.Sprintf("IF EXISTS (SELECT 1 FROM sys.availability_groups WHERE name = %s) DROP AVAILABILITY GROUP %s", nstr(g.Name), quoteName(g.Name)))
		}
		if copies && len(dbs) > 0 {
			var sql []string
			for _, db := range dbs {
				sql = append(sql, agDropCopy(db))
			}
			step(agdCopy, r.Name, "Delete the copies the group leaves, but only those that are RESTORING", sql...)
		}
	}
	if len(listeners) > 0 {
		p.Warnings = append(p.Warnings, "The listener goes with the group. Applications that connect to "+strings.Join(listeners, ", ")+" stop working.")
	}
	if len(away) > 0 {
		what := "What the group leaves there stays"
		if g.Cluster != "wsfc" {
			what = "The group and its copies stay there"
		}
		p.Warnings = append(p.Warnings, fmt.Sprintf("There is no sysadmin connection to %s. %s until you delete them by hand.", strings.Join(away, ", "), what))
	}
	if len(dbs) > 0 {
		if !copies {
			p.Warnings = append(p.Warnings, "The copies on the other servers stay, RESTORING. A new group with the same databases cannot be made until they are deleted.")
		}
		p.Warnings = append(p.Warnings, "After this the databases are only on "+g.Server+". They keep the FULL recovery model, so their logs still need backups.")
	}
	var w strings.Builder
	fmt.Fprintf(&w, "-- Delete the availability group %s. Each part runs on its own server.\n", oneLine(g.Name))
	for i, st := range p.Steps {
		fmt.Fprintf(&w, "\n-- %d. On %s: %s.\n%s;\n", i+1, oneLine(st.Server), st.Text, strings.Join(st.SQL, ";\n"))
	}
	p.Script = w.String()
	return p, nil
}

const agListenersOf = `SELECT l.dns_name FROM sys.availability_groups AS g JOIN sys.availability_group_listeners AS l ON l.group_id = g.group_id WHERE g.name = @p1`

func (s *server) agDeletePlan(ctx context.Context, group string, copies bool, peers map[string]engine.Server) (*engine.FailoverPlan, map[string]agPeer, error) {
	g, err := s.Availability(ctx, group)
	if err != nil {
		return nil, nil, err
	}
	var listeners []string
	if err := s.each(ctx, "", agListenersOf, []any{group}, func(scan func(...any) error) error {
		var name string
		err := scan(&name)
		listeners = append(listeners, name)
		return err
	}); err != nil {
		return nil, nil, err
	}
	in := agPeers(ctx, g.ID, peers)
	p, err := agDeletePlan(g, listeners, copies, func(name string) bool { return peerOf(in, name) != nil })
	return p, in, err
}

// AvailabilityDeletePlan implements engine.AvailabilityRemover.
func (s *server) AvailabilityDeletePlan(ctx context.Context, group string, copies bool, peers map[string]engine.Server) (*engine.FailoverPlan, error) {
	p, _, err := s.agDeletePlan(ctx, group, copies, peers)
	return p, err
}

// DeleteAvailability implements engine.AvailabilityRemover.
func (s *server) DeleteAvailability(ctx context.Context, group string, copies bool, script string, peers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	p, in, err := s.agDeletePlan(ctx, group, copies, peers)
	if err != nil {
		return nil, err
	}
	if p.Script != script {
		return nil, errors.New("The group has changed, and the steps with it. Look at them again.")
	}
	out := &engine.FailoverResult{Primary: p.Primary, Left: []string{}, Failed: []int{}}
	left := func(i int, err error) {
		out.Failed = append(out.Failed, i)
		out.Left = append(out.Left, fmt.Sprintf("On %s: %s\n%s;", p.Steps[i].Server, err, strings.Join(p.Steps[i].SQL, ";\n")))
	}
	for i, st := range p.Steps {
		progress(i, len(p.Steps))
		switch st.Kind {
		case agdDrop:
			if err := s.agExec(ctx, st.SQL[0]); err != nil {
				return nil, fmt.Errorf("%w\nNothing else was done.", err)
			}
		case agdPeer:
			if err := peerOf(in, st.Server).agRetry(ctx, st.SQL[0], agRetryFor); err != nil {
				left(i, err)
			}
		case agdCopy:
			if err := peerOf(in, st.Server).agDropCopies(ctx, group, st.SQL, agRetryFor); err != nil {
				left(i, err)
			}
		}
	}
	progress(len(p.Steps), len(p.Steps))
	return out, nil
}

// agDropCopies waits until the server has heard that the group is gone, then
// deletes what is left of it.
func (s *server) agDropCopies(ctx context.Context, group string, sql []string, limit time.Duration) error {
	for end := time.Now().Add(limit); ; time.Sleep(300 * time.Millisecond) {
		there, err := s.lines(ctx, "", "SELECT name FROM sys.availability_groups WHERE name = @p1", group)
		if err == nil && there == "" {
			break
		}
		if ctx.Err() != nil || time.Now().After(end) {
			if err == nil {
				err = errors.New("The group is still on this server, so its copies were not deleted.")
			}
			return err
		}
	}
	for _, q := range sql {
		if err := s.agRetry(ctx, q, limit); err != nil {
			return err
		}
	}
	return nil
}
