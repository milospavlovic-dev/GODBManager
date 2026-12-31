package mssql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

var (
	agBackups = map[string]string{"primary": "PRIMARY", "secondary_only": "SECONDARY_ONLY", "secondary": "SECONDARY", "none": "NONE"}
	agReads   = map[string]string{"no": "NO", "read_only": "READ_ONLY", "all": "ALL"}
)

// AvailabilityProps implements engine.AvailabilityEditor.
func (s *server) AvailabilityProps(ctx context.Context, group string) (*engine.AvailabilityProps, error) {
	g, err := s.Availability(ctx, group)
	if err != nil {
		return nil, err
	}
	if g.Role != "primary" {
		if g.Primary != "" && g.Role == "secondary" {
			return nil, fmt.Errorf("%s is a secondary. The group is changed on %s, the primary. Connect to it in Object Explorer first, as sysadmin.", g.Server, g.Primary)
		}
		return nil, fmt.Errorf("%s is not the primary of this group now.", g.Server)
	}
	p := &engine.AvailabilityProps{ID: g.ID, Name: g.Name, Cluster: g.Cluster, Primary: g.Server, Backup: g.Backup, Required: g.Required, Replicas: []engine.ReplicaProps{}}
	timeouts := map[string]int{}
	if err := s.each(ctx, "", "SELECT replica_server_name, COALESCE(session_timeout, 0) FROM sys.availability_replicas WHERE group_id = CONVERT(uniqueidentifier, @p1)", []any{g.ID}, func(scan func(...any) error) error {
		n, v := "", 0
		err := scan(&n, &v)
		timeouts[n] = v
		return err
	}); err != nil {
		return nil, err
	}
	for _, r := range g.Replicas {
		p.Replicas = append(p.Replicas, engine.ReplicaProps{Name: r.Name, Sync: r.Sync, Automatic: r.Automatic, Read: r.Read, Priority: r.Priority, Timeout: timeouts[r.Name]})
	}
	return p, nil
}

// agTakers are the secondaries that can take over without loss when all is
// well: by themselves in a cluster of Windows with auto.
func agTakers(p *engine.AvailabilityProps, auto bool) []string {
	out := []string{}
	ok := func(r engine.ReplicaProps) bool { return r.Sync && (!auto || r.Automatic) }
	if i := slices.IndexFunc(p.Replicas, func(r engine.ReplicaProps) bool { return strings.EqualFold(r.Name, p.Primary) }); i < 0 || !ok(p.Replicas[i]) {
		return out
	}
	for _, r := range p.Replicas {
		if !strings.EqualFold(r.Name, p.Primary) && ok(r) {
			out = append(out, r.Name)
		}
	}
	return out
}

// agChanges are the statements that make now what want is. The order
// matters: automatic failover needs synchronous commit at any time.
func agChanges(now, want *engine.AvailabilityProps) (sql, warnings []string, err error) {
	if len(want.Replicas) != len(now.Replicas) || want.ID != now.ID {
		return nil, nil, errors.New("The group has other servers than before. Open its properties again.")
	}
	if agBackups[want.Backup] == "" {
		return nil, nil, errors.New("Choose where the backups should run.")
	}
	syncs, before := 0, 0
	var first, last []string
	for i, w := range want.Replicas {
		n := now.Replicas[i]
		if w.Name != n.Name {
			return nil, nil, errors.New("The group has other servers than before. Open its properties again.")
		}
		mod := func(what string) string {
			return agSQL(now.Name, "MODIFY REPLICA ON "+nstr(n.Name)+" WITH ("+what+")")
		}
		if w.Sync {
			syncs++
		}
		if n.Sync {
			before++
		}
		switch {
		case w.Automatic && now.Cluster != "wsfc":
			return nil, nil, errors.New("Automatic failover is a setting of a Windows cluster only.")
		case w.Automatic && !w.Sync:
			return nil, nil, fmt.Errorf("%s: automatic failover needs synchronous commit.", n.Name)
		case agReads[w.Read] == "":
			return nil, nil, fmt.Errorf("%s: choose what the secondary lets in.", n.Name)
		case w.Priority < 0 || w.Priority > 100:
			return nil, nil, fmt.Errorf("%s: the backup priority is a number from 0 to 100.", n.Name)
		case w.Timeout != n.Timeout && (w.Timeout < 5 || w.Timeout > 3600):
			return nil, nil, fmt.Errorf("%s: the session timeout is a number of seconds from 5 to 3600.", n.Name)
		}
		if n.Automatic && !w.Automatic {
			first = append(first, mod("FAILOVER_MODE = MANUAL"))
		}
		if w.Sync != n.Sync {
			first = append(first, mod("AVAILABILITY_MODE = "+map[bool]string{true: "SYNCHRONOUS_COMMIT", false: "ASYNCHRONOUS_COMMIT"}[w.Sync]))
		}
		if !n.Automatic && w.Automatic {
			last = append(last, mod("FAILOVER_MODE = AUTOMATIC"))
		}
		if w.Read != n.Read {
			last = append(last, mod("SECONDARY_ROLE (ALLOW_CONNECTIONS = "+agReads[w.Read]+")"))
		}
		if w.Priority != n.Priority {
			last = append(last, mod(fmt.Sprintf("BACKUP_PRIORITY = %d", w.Priority)))
		}
		if w.Timeout != n.Timeout {
			last = append(last, mod(fmt.Sprintf("SESSION_TIMEOUT = %d", w.Timeout)))
			if w.Timeout < 10 {
				warnings = append(warnings, fmt.Sprintf("%s: with a session timeout under 10 seconds a busy server can be taken for one that is gone.", n.Name))
			}
		}
	}
	most := max(syncs-1, 0)
	switch {
	case now.Cluster == "external" && want.Required != now.Required:
		return nil, nil, errors.New("Pacemaker decides how many secondaries a commit waits for.")
	case now.Cluster != "external" && (want.Required < 0 || want.Required > most):
		return nil, nil, fmt.Errorf("A commit can wait for at most %d secondaries: that is how many synchronous ones there are.", most)
	case want.Required < now.Required:
		sql = append(sql, requiredSQL(now.Name, want.Required))
	}
	sql = append(append(sql, first...), last...)
	if want.Backup != now.Backup {
		sql = append(sql, agSQL(now.Name, "SET (AUTOMATED_BACKUP_PREFERENCE = "+agBackups[want.Backup]+")"))
	}
	if want.Required > now.Required {
		sql = append(sql, requiredSQL(now.Name, want.Required))
		if want.Required == most {
			warnings = append(warnings, "Every commit will wait for all synchronous secondaries. If one of them goes away, the databases cannot be changed until it is back.")
		}
	}
	if now.Cluster == "external" && syncs == 2 && before > 2 {
		// Seen on the test cluster: its agent sets the number to 0 then.
		warnings = append(warnings, "With only two synchronous servers Pacemaker does not make commits wait for a secondary that is away. What is committed meanwhile is only on the primary.")
	}
	if len(sql) == 0 {
		return nil, nil, errors.New("Nothing was changed.")
	}
	want.Primary = now.Primary
	for _, auto := range []bool{false, true} {
		if auto && now.Cluster != "wsfc" {
			break
		}
		before, after := agTakers(now, auto), agTakers(want, auto)
		how := map[bool]string{true: "by itself", false: "without loss of data"}[auto]
		if len(after) >= len(before) {
			continue
		}
		if len(after) == 0 {
			warnings = append(warnings, fmt.Sprintf("After this no server can take over %s when %s goes down.", how, now.Primary))
		} else {
			warnings = append(warnings, fmt.Sprintf("After this only %s can take over %s when %s goes down.", strings.Join(after, ", "), how, now.Primary))
		}
	}
	return sql, warnings, nil
}

func agPropsScript(now *engine.AvailabilityProps, sql []string) string {
	return fmt.Sprintf("-- Properties of %s. Runs on %s, the primary.\n%s;\n", oneLine(now.Name), oneLine(now.Primary), strings.Join(sql, ";\n"))
}

// AvailabilityPropsScript implements engine.AvailabilityEditor.
func (s *server) AvailabilityPropsScript(ctx context.Context, want engine.AvailabilityProps) (string, []string, error) {
	now, err := s.AvailabilityProps(ctx, want.Name)
	if err != nil {
		return "", nil, err
	}
	sql, warnings, err := agChanges(now, &want)
	if err != nil {
		return "", nil, err
	}
	return agPropsScript(now, sql), warnings, nil
}

// SaveAvailabilityProps implements engine.AvailabilityEditor.
func (s *server) SaveAvailabilityProps(ctx context.Context, want engine.AvailabilityProps, script string) error {
	now, err := s.AvailabilityProps(ctx, want.Name)
	if err != nil {
		return err
	}
	sql, _, err := agChanges(now, &want)
	if err != nil {
		return err
	}
	if agPropsScript(now, sql) != script {
		return errors.New("The group was changed meanwhile, and the script with it. Look at it again.")
	}
	for i, q := range sql {
		if err := s.agExec(ctx, q); err != nil {
			if i > 0 {
				return fmt.Errorf("%w\nThis failed: %s\nThe %d before it are done. Open the properties again to see what is left.", err, q, i)
			}
			return err
		}
	}
	return nil
}
