package mssql

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/engine"
)

// agHost is what a server says about itself before it is in a group.
type agHost struct {
	name, real, machine, domain, netbios string
	cluster, quorum, platform            string
	major, edition                       int
	hadr                                 bool
	endpoint, state, auth                string // the endpoint for the other servers, if there is one
	port                                 int
	account                              string // SQL Server runs as
	system                               string // what Windows calls its own account
}

const (
	agPort     = 5022
	agEndpoint = "Hadr_endpoint" // as SSMS names it
)

// agHost reads it with small queries: a slow server compiles them sooner.
func (s *server) agHost(ctx context.Context) (*agHost, error) {
	x := &agHost{}
	err := s.meta.QueryRowContext(ctx, `
SELECT COALESCE(@@SERVERNAME, N''), CONVERT(nvarchar(128), SERVERPROPERTY('ServerName')), CONVERT(nvarchar(128), SERVERPROPERTY('MachineName')), COALESCE(DEFAULT_DOMAIN(), N''),
       CONVERT(int, SERVERPROPERTY('ProductMajorVersion')), CONVERT(int, SERVERPROPERTY('EngineEdition')), CAST(COALESCE(CONVERT(int, SERVERPROPERTY('IsHadrEnabled')), 0) AS bit),
       COALESCE(SUSER_SNAME(0x010100000000000512000000), N'')`).Scan(&x.name, &x.real, &x.machine, &x.netbios, &x.major, &x.edition, &x.hadr, &x.system)
	if err != nil {
		return nil, serverError(err)
	}
	if x.major < 14 {
		return x, nil // the rest needs SQL Server 2017
	}
	if err := s.each(ctx, "", "SELECT host_platform FROM sys.dm_os_host_info", nil, func(scan func(...any) error) error { return scan(&x.platform) }); err != nil {
		return nil, err
	}
	if err := s.each(ctx, "", "SELECT COALESCE(cluster_name, N''), COALESCE(quorum_state_desc, N'') FROM sys.dm_hadr_cluster", nil, func(scan func(...any) error) error {
		return scan(&x.cluster, &x.quorum)
	}); err != nil {
		return nil, err
	}
	if err := s.each(ctx, "", `SELECT e.name, e.state_desc, e.connection_auth_desc, t.port FROM sys.database_mirroring_endpoints AS e
  JOIN sys.tcp_endpoints AS t ON t.endpoint_id = e.endpoint_id`, nil, func(scan func(...any) error) error {
		return scan(&x.endpoint, &x.state, &x.auth, &x.port)
	}); err != nil {
		return nil, err
	}
	if x.platform != "Windows" {
		return x, nil
	}
	if err := s.each(ctx, "", "SELECT service_account FROM sys.dm_server_services WHERE servicename LIKE N'SQL Server (%'", nil, func(scan func(...any) error) error { return scan(&x.account) }); err != nil {
		return nil, err
	}
	// Without it the short name is offered, which can be corrected.
	s.each(ctx, "", `DECLARE @d nvarchar(256);
EXEC master.dbo.xp_regread N'HKEY_LOCAL_MACHINE', N'SYSTEM\CurrentControlSet\Services\Tcpip\Parameters', N'Domain', @d OUTPUT, N'no_output';
SELECT COALESCE(@d, N'')`, nil, func(scan func(...any) error) error { return scan(&x.domain) })
	return x, nil
}

// agAccount is the login the other servers see when x connects to them: the
// service account, or that of the machine for the accounts of Windows itself.
func (x *agHost) agAccount() (string, error) {
	domain, user, ok := strings.Cut(x.account, `\`)
	low := strings.ToLower(domain)
	switch {
	case strings.EqualFold(x.account, "LocalSystem"), ok && (low == "nt authority" && !strings.EqualFold(user, "LocalService") || low == "nt service"):
		if x.netbios == "" || strings.EqualFold(x.netbios, "WORKGROUP") || strings.EqualFold(x.netbios, x.machine) {
			return "", errors.New("it is not in a Windows domain, so the other servers cannot recognize it. Make endpoints with certificates first")
		}
		return x.netbios + `\` + x.machine + "$", nil
	case !ok || domain == "" || domain == "." || low == "nt authority" || strings.EqualFold(domain, x.machine):
		return "", fmt.Errorf("SQL Server runs there as %q, which the other servers cannot recognize. Use a domain account (DOMAIN\\name)", x.account)
	}
	return x.account, nil
}

// agUnfit says why x cannot be in a group with first, the primary.
func (x *agHost) agUnfit(first *agHost) string {
	switch {
	case x.major < 14:
		return "It needs SQL Server 2017 or later."
	case x.edition != 3:
		return "Its edition has no availability groups of this kind (Enterprise or Developer is needed)."
	case !strings.EqualFold(x.name, x.real):
		return fmt.Sprintf("Its name in SQL Server is %q, but the machine is %q now. Correct it with sp_dropserver and sp_addserver.", x.name, x.real)
	case !x.hadr:
		return "Always On is not enabled. Turn it on in SQL Server Configuration Manager and start SQL Server again."
	case x.cluster != "" && x.quorum != "NORMAL_QUORUM":
		return "The cluster has no normal quorum now."
	case !strings.EqualFold(x.cluster, first.cluster):
		return fmt.Sprintf("It is not in the same cluster as %s.", first.name)
	case x.platform != first.platform:
		return fmt.Sprintf("%s runs on %s, and this one on %s.", first.name, first.platform, x.platform)
	case x.major < first.major:
		return fmt.Sprintf("Its SQL Server is older than that of %s.", first.name)
	case !(x.byWindows() && first.byWindows()) && !(x.byCertificate() && first.byCertificate()):
		return fmt.Sprintf("Its endpoint and that of %s do not accept each other: one knows servers only by certificates, the other only by Windows accounts. Give both the same kind of authentication (ALTER ENDPOINT).", first.name)
	case x.endpoint != "" && x.auth == "CERTIFICATE":
		return ""
	case x.endpoint == "" && x.platform != "Windows":
		return "It has no endpoint for the other servers. On Linux make one with a certificate first."
	}
	if _, err := x.agAccount(); err != nil {
		return "Not possible: " + err.Error() + "."
	}
	return ""
}

// byWindows and byCertificate say how the endpoint knows other servers. One
// that is missing is made with Windows authentication.
func (x *agHost) byWindows() bool { return x.endpoint == "" || x.auth != "CERTIFICATE" }
func (x *agHost) byCertificate() bool {
	return x.endpoint != "" && strings.Contains(x.auth, "CERTIFICATE")
}

func (x *agHost) address() string {
	if x.domain != "" {
		return x.machine + "." + x.domain
	}
	return x.machine
}

// agHosts asks all servers at once. The ones that fail are in silent.
func agHosts(ctx context.Context, servers map[string]*server) (hosts map[string]*agHost, silent map[string]error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	hosts, silent = map[string]*agHost{}, map[string]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, s := range servers {
		wg.Go(func() {
			x, err := s.agHost(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				silent[name] = err
			} else {
				hosts[name] = x
			}
		})
	}
	wg.Wait()
	return hosts, silent
}

func agServers(peers map[string]engine.Server) map[string]*server {
	out := map[string]*server{}
	for name, p := range peers {
		if s, ok := p.(*server); ok {
			out[name] = s
		}
	}
	return out
}

func (s *server) agCandidates(ctx context.Context) ([]engine.AvailabilityCandidate, error) {
	out := []engine.AvailabilityCandidate{}
	err := s.each(ctx, "", namesPrefix+`
SELECT d.name, COALESCE((SELECT SUM(CAST(f.size AS bigint)) / 128 FROM sys.master_files AS f WHERE f.database_id = d.database_id), 0),
       CASE WHEN d.state <> 0 THEN N'It is ' + d.state_desc + N'.' WHEN d.source_database_id IS NOT NULL THEN N'It is a snapshot.'
            WHEN d.replica_id IS NOT NULL THEN N'It is in an availability group already.' WHEN m.mirroring_guid IS NOT NULL THEN N'It is mirrored.'
            WHEN d.is_read_only = 1 THEN N'It is read-only.' WHEN d.user_access <> 0 THEN N'It is ' + d.user_access_desc + N'.'
            WHEN d.is_auto_close_on = 1 THEN N'AUTO_CLOSE is on.'
            WHEN d.is_encrypted = 1 THEN N'It is encrypted (TDE): its certificate has to be on the other servers first.' ELSE N'' END,
       CAST(CASE WHEN d.recovery_model = 1 THEN 0 ELSE 1 END AS bit), CAST(CASE WHEN r.last_log_backup_lsn IS NULL THEN 1 ELSE 0 END AS bit)
  FROM sys.databases AS d
  LEFT JOIN sys.database_mirroring AS m ON m.database_id = d.database_id
  LEFT JOIN sys.database_recovery_status AS r ON r.database_id = d.database_id
 WHERE d.database_id > 4 AND d.is_distributor = 0
 ORDER BY d.name`, nil, func(scan func(...any) error) error {
		var c engine.AvailabilityCandidate
		err := scan(&c.Name, &c.SizeMB, &c.Why, &c.Full, &c.Backup)
		c.Backup = c.Backup || c.Full
		out = append(out, c)
		return err
	})
	return out, err
}

// AvailabilityChoices implements engine.AvailabilityCreator.
func (s *server) AvailabilityChoices(ctx context.Context, peers map[string]engine.Server) (*engine.AvailabilityChoices, error) {
	first, err := s.agHost(ctx)
	if err != nil {
		return nil, err
	}
	out := &engine.AvailabilityChoices{Cluster: first.cluster, Servers: []engine.AvailabilityServer{}}
	add := func(x *agHost) {
		v := engine.AvailabilityServer{Name: x.name, Host: x.address(), Why: x.agUnfit(first)}
		if x.endpoint != "" {
			v.Endpoint = fmt.Sprint(x.port)
		}
		out.Servers = append(out.Servers, v)
	}
	add(first)
	hosts, silent := agHosts(ctx, agServers(peers))
	for _, x := range hosts {
		add(x)
	}
	for name, err := range silent {
		out.Servers = append(out.Servers, engine.AvailabilityServer{Name: name, Why: "It did not answer: " + err.Error()})
	}
	slices.SortFunc(out.Servers[1:], func(a, b engine.AvailabilityServer) int { return cmp.Compare(a.Name, b.Name) })
	out.Databases, err = s.agCandidates(ctx)
	return out, err
}

const (
	agcPrepare = "prepare"
	agcBackup  = "backup"
	agcCreate  = "create"
	agcJoin    = "join"
	agcAdd     = "add"
	agcWait    = "wait"
)

var agHostName = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?|\[[0-9A-Fa-f:.]+\])$`)

// agFirewall says what to run on which server: one line when all have the
// same port, otherwise one for each port.
func agFirewall(ports map[int][]string) string {
	var out []string
	for _, port := range slices.Sorted(maps.Keys(ports)) {
		on := "each server"
		if len(ports) > 1 {
			on = strings.Join(ports[port], ", ")
		}
		out = append(out, fmt.Sprintf("on %s: New-NetFirewallRule -DisplayName \"SQL Server Always On\" -Direction Inbound -Protocol TCP -LocalPort %d -Action Allow", on, port))
	}
	return strings.Join(out, "; ")
}

// agCreatePlan makes the plan from what the servers said. hosts has all the
// servers of the group.
func agCreatePlan(n engine.NewAvailability, hosts map[string]*agHost, dbs []engine.AvailabilityCandidate) (*engine.FailoverPlan, error) {
	switch {
	case strings.TrimSpace(n.Name) == "" || n.Name != strings.TrimSpace(n.Name):
		return nil, errors.New("Give the group a name, without spaces around it.")
	case len([]rune(n.Name)) > 128 || n.Name != oneLine(n.Name):
		return nil, errors.New("The name of the group is not possible.")
	case len(n.Replicas) < 2:
		return nil, errors.New("Choose at least one more server.")
	case len(n.Databases) == 0:
		return nil, errors.New("Choose at least one database.")
	}
	first := hosts[n.Replicas[0].Name]
	if first == nil {
		return nil, errors.New("Choose the servers again.")
	}
	wsfc := first.cluster != ""
	p := &engine.FailoverPlan{Primary: first.name, Targets: []engine.FailoverTarget{}, Steps: []engine.FailoverStep{}, Warnings: []string{}}
	step := func(kind, server, text string, sql ...string) {
		p.Steps = append(p.Steps, engine.FailoverStep{Kind: kind, Server: server, Text: text, SQL: sql})
	}
	seen := map[string]bool{}
	autos, open := 0, []string{}
	ports := map[int][]string{} // the servers on Windows by their port
	replicas := []string{}
	for _, r := range n.Replicas {
		x := hosts[r.Name]
		switch {
		case x == nil:
			return nil, fmt.Errorf("Connect to %s in Object Explorer first, as sysadmin.", r.Name)
		case seen[x.name]:
			return nil, fmt.Errorf("%s is chosen twice.", r.Name)
		case x.agUnfit(first) != "":
			return nil, fmt.Errorf("%s: %s", r.Name, x.agUnfit(first))
		case !agHostName.MatchString(r.Host):
			return nil, fmt.Errorf("%s: the address for the other servers is a name or an IP address, without a port.", r.Name)
		case r.Automatic && !wsfc:
			return nil, errors.New("Automatic failover needs a Windows cluster.")
		case r.Automatic && !r.Sync:
			return nil, fmt.Errorf("%s: automatic failover needs synchronous commit.", r.Name)
		case agReads[r.Read] == "":
			return nil, fmt.Errorf("%s: choose what the secondary lets in.", r.Name)
		}
		seen[x.name] = true
		if r.Automatic {
			autos++
		}
		port := x.port
		if x.endpoint == "" {
			port = agPort
		}
		if x.platform == "Windows" {
			open = append(open, fmt.Sprintf("%s (%d)", x.name, port))
			ports[port] = append(ports[port], x.name)
		}
		mode, over := "ASYNCHRONOUS_COMMIT", "MANUAL"
		if r.Sync {
			mode = "SYNCHRONOUS_COMMIT"
		}
		if r.Automatic {
			over = "AUTOMATIC"
		}
		replicas = append(replicas, fmt.Sprintf("    %s WITH (ENDPOINT_URL = %s, AVAILABILITY_MODE = %s, FAILOVER_MODE = %s,\n        SEEDING_MODE = AUTOMATIC, SECONDARY_ROLE (ALLOW_CONNECTIONS = %s))",
			nstr(x.name), nstr(fmt.Sprintf("TCP://%s:%d", r.Host, port)), mode, over, agReads[r.Read]))
	}
	for _, r := range n.Replicas {
		x := hosts[r.Name]
		var sql []string
		end := x.endpoint
		switch {
		case end == "":
			end = agEndpoint
			sql = append(sql, fmt.Sprintf("CREATE ENDPOINT %s STATE = STARTED AS TCP (LISTENER_PORT = %d)\n    FOR DATABASE_MIRRORING (ROLE = ALL, AUTHENTICATION = WINDOWS NEGOTIATE, ENCRYPTION = REQUIRED ALGORITHM AES)", quoteName(end), agPort))
		case x.state != "STARTED":
			sql = append(sql, "ALTER ENDPOINT "+quoteName(end)+" STATE = STARTED")
		}
		if x.auth != "CERTIFICATE" {
			done := map[string]bool{}
			for _, o := range n.Replicas {
				if o.Name == r.Name {
					continue
				}
				login, err := hosts[o.Name].agAccount()
				if err != nil {
					return nil, fmt.Errorf("%s: %s.", o.Name, err)
				}
				if low := strings.ToLower(login); !done[low] {
					done[low] = true
					sql = append(sql, fmt.Sprintf("IF SUSER_ID(%s) IS NULL CREATE LOGIN %s FROM WINDOWS", nstr(login), quoteName(login)),
						// SQL Server refuses a grant to oneself.
						fmt.Sprintf("IF SUSER_SNAME() <> %s GRANT CONNECT ON ENDPOINT::%s TO %s", nstr(login), quoteName(end), quoteName(login)))
				}
			}
		}
		if wsfc && x.system != "" {
			// The cluster looks after the group with this account.
			sql = append(sql, fmt.Sprintf("IF SUSER_ID(%s) IS NULL CREATE LOGIN %s FROM WINDOWS", nstr(x.system), quoteName(x.system)),
				fmt.Sprintf("GRANT ALTER ANY AVAILABILITY GROUP, CONNECT SQL, VIEW SERVER STATE TO %s", quoteName(x.system)))
		}
		sql = append(sql, "IF NOT EXISTS (SELECT 1 FROM sys.dm_xe_sessions WHERE name = N'AlwaysOn_health') ALTER EVENT SESSION AlwaysOn_health ON SERVER STATE = START",
			"ALTER EVENT SESSION AlwaysOn_health ON SERVER WITH (STARTUP_STATE = ON)")
		text := "Let the other servers in, and keep a record of the health of the group"
		if x.endpoint == "" {
			text = fmt.Sprintf("Open port %d for the other servers, let their accounts in, and keep a record of the health of the group", agPort)
		}
		step(agcPrepare, x.name, text, sql...)
	}
	var backups, adds, names []string
	for _, name := range n.Databases {
		i := slices.IndexFunc(dbs, func(d engine.AvailabilityCandidate) bool { return d.Name == name })
		if i < 0 {
			return nil, fmt.Errorf("The database %s is no longer on the server.", name)
		}
		d := dbs[i]
		if d.Why != "" {
			return nil, fmt.Errorf("%s: %s", name, d.Why)
		}
		if slices.Contains(names, name) {
			return nil, fmt.Errorf("%s is chosen twice.", name)
		}
		names = append(names, name)
		if d.Full {
			backups = append(backups, "ALTER DATABASE "+quoteName(name)+" SET RECOVERY FULL")
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s gets the FULL recovery model. From then on its log grows until it is backed up, so it needs regular log backups.", name))
		}
		if d.Backup {
			backups = append(backups, fmt.Sprintf("BACKUP DATABASE %s TO DISK = %s WITH CHECKSUM", quoteName(name), nstr(agBackupFile(name))))
		}
		adds = append(adds, agSQL(n.Name, "ADD DATABASE "+quoteName(name)))
	}
	if len(backups) > 0 {
		step(agcBackup, first.name, "Prepare the databases. A group takes only those in FULL recovery with a full backup, which goes to the default backup folder", backups...)
	}
	with, join := "CLUSTER_TYPE = NONE", " WITH (CLUSTER_TYPE = NONE)"
	if wsfc {
		with, join = "CLUSTER_TYPE = WSFC, DB_FAILOVER = ON", ""
	}
	step(agcCreate, first.name, "Make the group", fmt.Sprintf("CREATE AVAILABILITY GROUP %s WITH (%s, AUTOMATED_BACKUP_PREFERENCE = SECONDARY)\nFOR REPLICA ON\n%s", quoteName(n.Name), with, strings.Join(replicas, ",\n")))
	for _, r := range n.Replicas[1:] {
		step(agcJoin, hosts[r.Name].name, "Join the group, and let it make the databases here", agSQL(n.Name, "JOIN"+join), agSQL(n.Name, "GRANT CREATE ANY DATABASE"))
	}
	step(agcAdd, first.name, "Add the databases. SQL Server copies them to the other servers itself", adds...)
	step(agcWait, first.name, "Wait until the other servers have the databases")
	if len(open) > 0 {
		p.Warnings = append(p.Warnings, "The firewall of Windows has to let the other servers in, which SQL Server cannot arrange: "+strings.Join(open, ", ")+". In PowerShell as administrator "+agFirewall(ports))
	}
	if !wsfc {
		p.Warnings = append(p.Warnings, "Without a cluster every failover is by hand.")
	} else if !n.Replicas[0].Automatic || autos < 2 {
		p.Warnings = append(p.Warnings, "No server takes over by itself: that needs Automatic on the primary and on one more server.")
	}
	p.Warnings = append(p.Warnings, "The group has no listener. The applications connect to the name of a server until you add one, with Add Listener on the group.")
	var w strings.Builder
	fmt.Fprintf(&w, "-- New availability group %s. Each part runs on its own server.\n", oneLine(n.Name))
	for i, st := range p.Steps {
		fmt.Fprintf(&w, "\n-- %d. On %s: %s.\n", i+1, oneLine(st.Server), st.Text)
		if len(st.SQL) > 0 {
			fmt.Fprintf(&w, "%s;\n", strings.Join(st.SQL, ";\n"))
		}
	}
	p.Script = w.String()
	return p, nil
}

// agBackupFile is a name without a folder, so that SQL Server takes its own
// for backups. A backup is added to a file that is there, never written over.
func agBackupFile(db string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, db) + "_before_ag.bak"
}

// AvailabilityCreatePlan implements engine.AvailabilityCreator.
func (s *server) AvailabilityCreatePlan(ctx context.Context, n engine.NewAvailability, peers map[string]engine.Server) (*engine.FailoverPlan, error) {
	p, _, err := s.agCreatePlan(ctx, n, peers)
	return p, err
}

func (s *server) agCreatePlan(ctx context.Context, n engine.NewAvailability, peers map[string]engine.Server) (*engine.FailoverPlan, map[string]*server, error) {
	if len(n.Replicas) == 0 {
		return nil, nil, errors.New("Choose the servers.")
	}
	all, in := agServers(peers), map[string]*server{n.Replicas[0].Name: s}
	for _, r := range n.Replicas[1:] {
		o := all[r.Name]
		if o == nil {
			return nil, nil, fmt.Errorf("Connect to %s in Object Explorer first, as sysadmin.", r.Name)
		}
		in[r.Name] = o
	}
	hosts, silent := agHosts(ctx, in)
	for name, err := range silent {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	if x := hosts[n.Replicas[0].Name]; x.name != n.Replicas[0].Name {
		return nil, nil, fmt.Errorf("The primary is %s, the server the wizard was opened on.", x.name)
	}
	dbs, err := s.agCandidates(ctx)
	if err != nil {
		return nil, nil, err
	}
	p, err := agCreatePlan(n, hosts, dbs)
	if err != nil {
		return nil, nil, err
	}
	folders, err := s.agConflicts(ctx, n, in)
	p.Warnings = append(folders, p.Warnings...)
	return p, in, err
}

// agConflicts looks for what is in the way on the servers: a group or a
// database of the same name, or the files of one. It returns the folders
// that are missing.
func (s *server) agConflicts(ctx context.Context, n engine.NewAvailability, in map[string]*server) ([]string, error) {
	for _, r := range n.Replicas {
		v, err := in[r.Name].lines(ctx, "", "SELECT name FROM sys.availability_groups WHERE name = @p1", n.Name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		if v != "" {
			return nil, fmt.Errorf("%s has an availability group %s already.", r.Name, v)
		}
	}
	files := map[string][]string{}
	for _, db := range n.Databases {
		v, err := s.lines(ctx, "\n", filesOfDatabase, db)
		if err != nil {
			return nil, err
		}
		files[db] = strings.Split(v, "\n")
	}
	missing := []string{}
	for _, r := range n.Replicas[1:] {
		o := in[r.Name]
		for _, db := range n.Databases {
			v, err := o.lines(ctx, "", "SELECT name FROM sys.databases WHERE name = @p1", db)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", r.Name, err)
			}
			if v != "" {
				return nil, fmt.Errorf("%s has a database %s already. The group makes its own copy there, so drop or rename that one first.", r.Name, v)
			}
			for _, f := range files[db] {
				var there, folder bool
				if err := o.each(ctx, "", "SELECT file_exists, parent_directory_exists FROM sys.dm_os_file_exists(@p1)", []any{f}, func(scan func(...any) error) error { return scan(&there, &folder) }); err != nil {
					return nil, fmt.Errorf("%s: %w", r.Name, err)
				}
				if there {
					return nil, fmt.Errorf("%s has a file %s already, so the copy of %s cannot be made there.", r.Name, f, db)
				}
				if at := strings.LastIndexAny(f, `\/`); !folder && at > 0 {
					if w := fmt.Sprintf("%s has no folder %s. Make it there first, or the databases may not be copied.", r.Name, f[:at]); !slices.Contains(missing, w) {
						missing = append(missing, w)
					}
				}
			}
		}
	}
	return missing, nil
}

// CreateAvailability implements engine.AvailabilityCreator. Up to CREATE a
// step that fails ends it, and it can be started again: the steps do nothing
// where their work is done. After it the rest is done as far as it goes.
func (s *server) CreateAvailability(ctx context.Context, n engine.NewAvailability, script string, peers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	p, in, err := s.agCreatePlan(ctx, n, peers)
	if err != nil {
		return nil, err
	}
	if p.Script != script {
		return nil, errors.New("Something has changed on the servers, and the steps with it. Look at them again.")
	}
	out := &engine.FailoverResult{Primary: p.Primary, Left: []string{}, Failed: []int{}}
	left := func(i int, err error, sql []string) {
		if !slices.Contains(out.Failed, i) {
			out.Failed = append(out.Failed, i)
		}
		text := fmt.Sprintf("On %s: %s", p.Steps[i].Server, err)
		if len(sql) > 0 {
			text += "\n" + strings.Join(sql, ";\n") + ";"
		}
		out.Left = append(out.Left, text)
	}
	primary := true
	for i, st := range p.Steps {
		progress(i, len(p.Steps))
		on := in[st.Server]
		switch st.Kind {
		case agcPrepare, agcBackup, agcCreate:
			for _, q := range st.SQL {
				if err := on.agExec(ctx, q); err != nil {
					return nil, fmt.Errorf("On %s: %w\nThis failed: %s\nThe group was not made. Once this is solved, start again: what is done already is not done twice.", st.Server, err, q)
				}
			}
			if st.Kind == agcCreate && !s.becomes(ctx, n.Name, "primary", time.Minute) {
				primary = false
				left(i, errors.New("The group is made, but this server did not become its primary in a minute. Look at the dashboard and at the log of the cluster."), nil)
			}
		case agcJoin:
			for k, q := range st.SQL {
				if err := on.agRetry(ctx, q, 15*time.Second); err != nil {
					left(i, err, st.SQL[k:])
					break
				}
			}
		case agcAdd:
			if !primary {
				left(i, errors.New("The databases can be added once it is the primary."), st.SQL)
				continue
			}
			for _, q := range st.SQL {
				if err := s.agExec(ctx, q); err != nil {
					left(i, err, []string{q})
				}
			}
		case agcWait:
			if len(out.Left) > 0 {
				continue // it would wait for nothing
			}
			if err := s.agArrives(ctx, n, time.Minute, 10*time.Minute); err != nil {
				left(i, err, nil)
			}
		}
	}
	progress(len(p.Steps), len(p.Steps))
	return out, nil
}

// agArrives waits until all secondaries are connected and have the databases.
func (s *server) agArrives(ctx context.Context, n engine.NewAvailability, connect, copied time.Duration) error {
	start := time.Now()
	var failing time.Time // when a copy that failed was first seen
	for ; ; time.Sleep(time.Second) {
		g, err := s.Availability(ctx, n.Name)
		if err == nil {
			err = agArrived(g, len(n.Databases))
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return err
		}
		if away := (agAway{}); errors.As(err, &away) {
			if time.Since(start) > connect {
				return err
			}
			continue
		}
		why, e := s.lines(ctx, "\n", `SELECT DISTINCT d.database_name + N' on ' + r.replica_server_name + N': ' + COALESCE(a.failure_state_desc, N'')
  FROM sys.availability_groups AS g
  JOIN sys.dm_hadr_automatic_seeding AS a ON a.ag_id = g.group_id
  JOIN sys.availability_databases_cluster AS d ON d.group_database_id = a.ag_db_id
  JOIN sys.availability_replicas AS r ON r.replica_id = a.ag_remote_replica_id
 WHERE g.name = @p1 AND a.current_state = N'FAILED'
   AND NOT EXISTS (SELECT 1 FROM sys.dm_hadr_automatic_seeding AS b WHERE b.ag_db_id = a.ag_db_id AND b.ag_remote_replica_id = a.ag_remote_replica_id AND b.start_time > a.start_time)`, n.Name)
		if e != nil || why == "" {
			failing = time.Time{}
		} else if failing.IsZero() {
			failing = time.Now()
		} else if time.Since(failing) > 15*time.Second {
			return fmt.Errorf("The group is made, but SQL Server could not copy a database.\n%s\nThe error log of that server says more.", why)
		}
		if time.Since(start) > copied {
			return fmt.Errorf("The group is made, and the databases are still being copied: %w This goes on by itself; follow it on the dashboard.", err)
		}
	}
}

// agAway is a secondary the primary has no connection to.
type agAway struct{ name, why string }

func (a agAway) Error() string {
	return fmt.Sprintf("The group is made, but the primary has no connection to %s. %s\nMost often the firewall there does not let the port of the endpoint in, or the address is not right. The databases are copied as soon as the servers can reach each other.", a.name, a.why)
}

func agArrived(g *engine.AvailabilityGroup, databases int) error {
	for _, r := range g.Replicas {
		if strings.EqualFold(r.Name, g.Server) {
			continue
		}
		if !r.Connected {
			return agAway{r.Name, r.Error}
		}
		have := 0
		for _, d := range g.Copies {
			if d.Replica == r.Name && d.Known && (d.State == "SYNCHRONIZED" || !r.Sync && d.State == "SYNCHRONIZING") {
				have++
			}
		}
		if have < databases {
			return fmt.Errorf("%s has %d of %d.", r.Name, have, databases)
		}
	}
	return nil
}
