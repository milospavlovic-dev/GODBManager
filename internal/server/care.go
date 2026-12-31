package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/audit"
	"godbmanager/internal/auth"
	"godbmanager/internal/cluster"
	"godbmanager/internal/engine"
	"godbmanager/internal/store"
	"godbmanager/internal/terminal"
)

// What GODBManager does by itself for an availability group (ADR-0025):
// repairs a stuck secondary, also when no browser is open, and moves a group
// of Pacemaker over SSH.

const (
	careEvery = 10 * time.Second
	// careStuck is how long a secondary must be stuck. A failover in a
	// cluster takes about a minute, but it is not stuck all that time.
	careStuck    = 45 * time.Second
	careAfterOK  = 2 * time.Minute
	careAfterBad = 20 * time.Minute
)

var errOnlyLocal = errors.New("This works only when GODBManager runs on your own computer: over the network the saved passwords cannot be opened without your browser.")

// careEvent is a repair that was done without the user.
type careEvent struct {
	At     string `json:"at"`
	Server string `json:"server"`
	Error  string `json:"error"`
}

// carer remembers what was seen of the groups.
type carer struct {
	mu      sync.Mutex
	events  map[string][]careEvent // by the id of the group
	trouble map[string]string      // why a group cannot be watched
	marks   map[string]string      // files that are there while a terminal prepares the servers
}

func (c *carer) add(id string, e careEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.events == nil {
		c.events = map[string][]careEvent{}
	}
	l := append([]careEvent{e}, c.events[id]...)
	c.events[id] = l[:min(len(l), 5)]
}

func (c *carer) setTrouble(id, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.trouble == nil {
		c.trouble = map[string]string{}
	}
	c.trouble[id] = text
}

// mark makes the file that says that the terminal is not done.
func (c *carer) mark(id string) (string, error) {
	f, err := os.CreateTemp("", "godbm-terminal-*")
	if err != nil {
		return "", err
	}
	f.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.marks == nil {
		c.marks = map[string]string{}
	}
	if old := c.marks[id]; old != "" {
		os.Remove(old)
	}
	c.marks[id] = f.Name()
	return f.Name(), nil
}

func (c *carer) waiting(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.marks[id] == "" {
		return false
	}
	_, err := os.Stat(c.marks[id])
	return err == nil
}

func (c *carer) of(id string) ([]careEvent, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]careEvent{}, c.events[id]...), c.trouble[id]
}

// stuckWatch says when a stuck server is to be repaired.
type stuckWatch struct {
	since map[string]time.Time
	next  map[string]time.Time // not before
}

func (w *stuckWatch) due(stuck []string, now time.Time) string {
	if w.since == nil {
		w.since, w.next = map[string]time.Time{}, map[string]time.Time{}
	}
	for n := range w.since {
		if !slices.Contains(stuck, n) {
			delete(w.since, n)
		}
	}
	due := ""
	for _, n := range stuck {
		if w.since[n].IsZero() {
			w.since[n] = now
		}
		if due == "" && now.Sub(w.since[n]) >= careStuck && !now.Before(w.next[n]) {
			due = n
		}
	}
	return due
}

func (w *stuckWatch) tried(name string, ok bool, now time.Time) {
	w.next[name] = now.Add(map[bool]time.Duration{true: careAfterOK, false: careAfterBad}[ok])
	delete(w.since, name)
}

// CareForGroups watches the groups with automatic repair until ctx ends.
func (s *Server) CareForGroups(ctx context.Context) {
	if s.cfg.Link == nil {
		return
	}
	running := map[string]context.CancelFunc{}
	t := time.NewTicker(careEvery)
	defer t.Stop()
	for {
		want := map[string]bool{}
		for _, g := range s.cfg.Store.Groups() {
			if !g.Repair || g.Owner != auth.LocalOwner.ID {
				continue
			}
			want[g.ID] = true
			if running[g.ID] == nil {
				gctx, cancel := context.WithCancel(ctx)
				running[g.ID] = cancel
				go s.guard("care", func() { s.careFor(gctx, g.ID) }, nil)
			}
		}
		for id, cancel := range running {
			if !want[id] {
				cancel()
				delete(running, id)
				s.care.setTrouble(id, "")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// held is a connection of the watcher.
type held struct {
	pool *poolEntry
	wait time.Duration // after a failure: a wrong password must not lock the login
	next time.Time
	err  error
}

func (s *Server) careFor(ctx context.Context, id string) {
	conns := map[string]*held{}
	defer func() {
		for _, h := range conns {
			if h.pool != nil {
				s.release(h.pool)
			}
		}
	}()
	watch := &stuckWatch{}
	t := time.NewTicker(careEvery)
	defer t.Stop()
	for {
		if g := s.cfg.Store.Group(auth.LocalOwner.ID, id); g.Repair {
			s.careOnce(ctx, g, conns, watch)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) careOnce(ctx context.Context, g store.GroupCare, conns map[string]*held, watch *stuckWatch) {
	for p, h := range conns {
		if !slices.Contains(g.Profiles, p) {
			if h.pool != nil {
				s.release(h.pool)
			}
			delete(conns, p)
		}
	}
	var wg sync.WaitGroup
	for _, p := range g.Profiles {
		h := conns[p]
		if h == nil {
			h = &held{}
			conns[p] = h
		}
		if time.Now().Before(h.next) {
			continue
		}
		wg.Go(func() {
			// Again each time, so that an edited connection is used as it is
			// now. An open pool is only counted once more.
			octx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			e, err := s.acquire(octx, "", auth.LocalOwner, p, nil)
			if h.pool != nil {
				s.release(h.pool)
			}
			if h.pool, h.err = e, err; err != nil {
				h.pool = nil
				h.wait = min(max(2*h.wait, time.Minute), 30*time.Minute)
				h.next = time.Now().Add(h.wait)
			} else {
				h.wait, h.next = 0, time.Time{}
			}
		})
	}
	wg.Wait()
	servers := map[string]engine.Server{}
	trouble := ""
	var any *poolEntry
	for _, p := range g.Profiles {
		h := conns[p]
		if h.pool == nil {
			trouble = "One of its servers cannot be reached with the saved connection: " + h.err.Error()
			continue
		}
		if !h.pool.caps.Features.Maintenance {
			trouble = h.pool.info().ServerName + ": the login is not a sysadmin any more."
			continue
		}
		servers[h.pool.info().ServerName] = h.pool.srv
		any = h.pool
	}
	s.care.setTrouble(g.ID, trouble)
	if any == nil || ctx.Err() != nil {
		return
	}
	k, ok1 := any.srv.(engine.AvailabilityKeeper)
	r, ok2 := any.srv.(engine.AvailabilityRescuer)
	if !ok1 || !ok2 {
		return
	}
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := k.AvailabilityView(vctx, g.Name, g.ID, any.info().ServerName, servers)
	if err != nil || !v.Whole || v.Old != "" {
		watch.due(nil, time.Now()) // the roles are not settled: count from the start
		return
	}
	var stuck []string
	for _, x := range v.Replicas {
		if x.Stuck {
			stuck = append(stuck, x.Name)
		}
	}
	name := watch.due(stuck, time.Now())
	if name == "" {
		return
	}
	if _, busy := s.failovers.LoadOrStore(g.Name, true); busy {
		return
	}
	defer s.failovers.Delete(g.Name)
	done, err := s.changes.begin("repair of " + g.Name)
	if err != nil {
		return
	}
	defer done()
	rctx, cancel2 := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel2()
	plan, err := r.RepairPlan(rctx, g.Name, g.ID, name, servers)
	if err != nil {
		return // it is not stuck any more, or it cannot be reached
	}
	err = s.audited(audit.Entry{Owner: g.Owner, Address: "automatic", Server: name, Login: any.info().Login, Action: "ag.repair", Target: g.Name + " on " + name, Script: plan.Script}, func() error {
		_, err := r.Repair(rctx, g.Name, g.ID, name, plan.Script, servers, func(int, int) {})
		return err
	})
	watch.tried(name, err == nil, time.Now())
	e := careEvent{At: time.Now().Format("2006-01-02 15:04:05"), Server: name}
	if err != nil {
		e.Error = err.Error()
		s.log.Warn("automatic repair", "group", g.Name, "server", name, "err", err)
	} else {
		s.log.Info("automatic repair", "group", g.Name, "server", name)
	}
	s.care.add(g.ID, e)
}

// careState is what the dashboard shows of it.
type careState struct {
	Local   bool           `json:"local"`
	Repair  bool           `json:"repair"`
	Nodes   []cluster.Node `json:"nodes"`
	Events  []careEvent    `json:"events"`
	Trouble string         `json:"trouble"`
}

type nodeCheck struct {
	cluster.Node
	Fingerprint string `json:"fingerprint"`
	Known       bool   `json:"known"` // the key was accepted before
	State       string `json:"state"`
	Error       string `json:"error"`
}

// careCall sets up what is done without the user.
func (q *querySocket) careCall(ctx context.Context, c *oeConn, k engine.AvailabilityKeeper, m inMsg) (any, error) {
	var args struct {
		Group string         `json:"group"`
		On    bool           `json:"on"`
		Nodes []cluster.Node `json:"nodes"`
		User  string         `json:"user"`
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	s := q.srv
	local := s.cfg.Link != nil
	if m.Call != "ag.care" {
		if !local {
			return nil, errOnlyLocal
		}
		if !c.pool.caps.Features.Maintenance {
			return nil, errors.New("This needs a login with the sysadmin role.")
		}
	}
	g, err := k.Availability(ctx, args.Group)
	if err != nil {
		return nil, err
	}
	owner := q.sess.Owner
	switch m.Call {
	case "ag.care":
		out := careState{Local: local && c.pool.caps.Features.Maintenance, Nodes: []cluster.Node{}}
		if local {
			x := s.cfg.Store.Group(owner.ID, g.ID)
			out.Repair = x.Repair
			out.Nodes = append(out.Nodes, x.Nodes...)
			out.Events, out.Trouble = s.care.of(g.ID)
		}
		return out, nil
	case "ag.care-repair":
		var profiles []string
		if args.On && g.Cluster == "wsfc" {
			return nil, errors.New("Automatic repair is not available in a Windows cluster.")
		}
		if args.On {
			if profiles, err = q.groupProfiles(ctx, c, g); err != nil {
				return nil, err
			}
		}
		target := fmt.Sprintf("automatic repair of %s: %s", g.Name, map[bool]string{true: "on", false: "off"}[args.On])
		return nil, q.audited(c, "", m.Call, target, "", func() error {
			return s.cfg.Store.ChangeGroup(owner.ID, g.ID, func(x *store.GroupCare) { x.Name, x.Repair, x.Profiles = g.Name, args.On, profiles })
		})
	case "ag.cluster":
		key, err := s.cfg.Store.SSHKey()
		if err != nil {
			return nil, err
		}
		script, err := cluster.InstallScript(key)
		if err != nil {
			return nil, err
		}
		nodes := s.cfg.Store.Group(owner.ID, g.ID).Nodes
		if len(nodes) == 0 {
			nodes = q.guessNodes(g)
		}
		return map[string]any{"script": script, "nodes": nodes}, nil
	case "ag.cluster-waiting":
		return s.care.waiting(g.ID), nil
	case "ag.cluster-terminal":
		key, err := s.cfg.Store.SSHKey()
		if err != nil {
			return nil, err
		}
		if len(args.Nodes) > 20 {
			return nil, errors.New("too many servers")
		}
		var at []string
		for _, n := range args.Nodes {
			at = append(at, n.Address)
		}
		mark, err := s.care.mark(g.ID)
		if err != nil {
			return nil, err
		}
		cmd, err := cluster.SetupCommand(key, mark, args.User, at)
		if err != nil {
			os.Remove(mark)
			return nil, err
		}
		target := fmt.Sprintf("terminal for the access to the cluster of %s: %s", g.Name, strings.Join(at, ", "))
		return nil, q.audited(c, "", m.Call, target, "", func() error {
			err := terminal.Open(cmd)
			if err != nil {
				os.Remove(mark)
			}
			return err
		})
	case "ag.cluster-check", "ag.cluster-save":
		key, err := s.cfg.Store.SSHKey()
		if err != nil {
			return nil, err
		}
		if len(args.Nodes) > 20 {
			return nil, errors.New("too many servers")
		}
		out := checkNodes(ctx, key, g.Name, args.Nodes)
		if m.Call == "ag.cluster-check" {
			return out, nil
		}
		target := fmt.Sprintf("access to the cluster of %s:", g.Name)
		for _, n := range out {
			if n.HostKey == "" || n.Error != "" {
				return nil, fmt.Errorf("%s: %s", n.Server, n.Error)
			}
			target += fmt.Sprintf(" %s (%s, %s)", n.Server, n.Address, n.Fingerprint)
		}
		if len(out) == 0 {
			target += " removed"
		}
		return nil, q.audited(c, "", m.Call, target, "", func() error {
			return s.cfg.Store.ChangeGroup(owner.ID, g.ID, func(x *store.GroupCare) { x.Name, x.Nodes = g.Name, args.Nodes })
		})
	}
	return nil, errors.New("unknown call")
}

// checkNodes asks the servers of a cluster at once. A node without a key
// that was accepted gets the one it shows, for the user to compare.
func checkNodes(ctx context.Context, key, group string, nodes []cluster.Node) []nodeCheck {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out := make([]nodeCheck, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Go(func() {
			x := nodeCheck{Node: n, Known: n.HostKey != ""}
			state, seen, err := cluster.Status(ctx, key, n, group)
			if x.State = state; err != nil {
				x.Error = err.Error()
			}
			if !x.Known {
				x.HostKey = seen
			}
			x.Fingerprint = cluster.Fingerprint(cmpText(seen, x.HostKey))
			out[i] = x
		})
	}
	wg.Wait()
	return out
}

func cmpText(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// groupProfiles finds a saved connection of a sysadmin to every server of the group.
func (q *querySocket) groupProfiles(ctx context.Context, c *oeConn, g *engine.AvailabilityGroup) ([]string, error) {
	byName := map[string]string{}
	q.mu.Lock()
	for _, o := range q.oe {
		if o.pool.caps.Features.Maintenance && o.pool.info().Listener == "" {
			if p, err := q.srv.cfg.Store.Profile(q.sess.Owner.ID, o.profile); err == nil && p.HasPassword() {
				byName[strings.ToLower(o.pool.info().ServerName)] = o.profile
			}
		}
	}
	q.mu.Unlock()
	var out, missing []string
	for _, r := range g.Replicas {
		if p := byName[strings.ToLower(r.Name)]; p != "" {
			out = append(out, p)
		} else {
			missing = append(missing, r.Name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("Connect in Object Explorer to %s first, as sysadmin and with Remember password: without that GODBManager cannot work when nobody is here.", strings.Join(missing, ", "))
	}
	return out, nil
}

// guessNodes takes the addresses from the connections to the servers.
func (q *querySocket) guessNodes(g *engine.AvailabilityGroup) []cluster.Node {
	hosts := map[string]string{}
	q.mu.Lock()
	for _, o := range q.oe {
		if o.pool.info().Listener != "" {
			continue // its address moves
		}
		if p, err := q.srv.cfg.Store.Profile(q.sess.Owner.ID, o.profile); err == nil {
			host, _, _ := strings.Cut(strings.TrimPrefix(p.Server, "tcp:"), ",")
			hosts[strings.ToLower(o.pool.info().ServerName)] = host
		}
	}
	q.mu.Unlock()
	out := []cluster.Node{}
	for _, r := range g.Replicas {
		out = append(out, cluster.Node{Server: r.Name, Address: cmpText(hosts[strings.ToLower(r.Name)], r.Name)})
	}
	return out
}

// clusterPlan turns the script for a shell into what GODBManager does
// itself, when it has access to the cluster.
func (q *querySocket) clusterPlan(ctx context.Context, k engine.AvailabilityKeeper, p *engine.FailoverPlan, group, target string) (id string, nodes []cluster.Node) {
	if !p.ByHand || q.srv.cfg.Link == nil {
		return "", nil
	}
	g, err := k.Availability(ctx, group)
	if err != nil {
		return "", nil
	}
	id = g.ID
	nodes = q.srv.cfg.Store.Group(q.sess.Owner.ID, id).Nodes
	if len(nodes) == 0 {
		return "", nil
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Server)
	}
	p.ByHand = false
	p.Steps = []engine.FailoverStep{
		{Server: "Pacemaker", Text: "Move the primary and settle. Then the preference for this server is taken back"},
		{Server: target, Text: "Is the primary, and takes changes"},
	}
	p.Script = fmt.Sprintf("# Over SSH as %s, on the first of these that answers: %s\nsudo /usr/local/sbin/godbm-cluster \"move %s %s\"\n", cluster.User, strings.Join(names, ", "), group, target)
	return id, nodes
}

// clusterMove has the cluster do the failover.
func (q *querySocket) clusterMove(ctx context.Context, k engine.AvailabilityKeeper, nodes []cluster.Node, group, id, target, asked string, peers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	key, err := q.srv.cfg.Store.SSHKey()
	if err != nil {
		return nil, err
	}
	progress(0, 2)
	var by *cluster.Node
	var why []string
	for i, x := range checkNodes(ctx, key, group, nodes) {
		if x.Error == "" && by == nil {
			by = &nodes[i]
		} else if x.Error != "" {
			why = append(why, x.Server+": "+x.Error)
		}
	}
	if by == nil {
		return nil, fmt.Errorf("No server of the cluster could be asked, and nothing has changed.\n%s", strings.Join(why, "\n"))
	}
	mctx, cancel := context.WithTimeout(ctx, 220*time.Second)
	defer cancel()
	said, merr := cluster.Move(mctx, key, *by, group, target)
	progress(1, 2)
	limit := 60 * time.Second
	if merr != nil {
		limit = 5 * time.Second
	}
	for end := time.Now().Add(limit); ; time.Sleep(time.Second) {
		v, err := k.AvailabilityView(ctx, group, id, asked, peers)
		if err == nil && v.Whole && v.Old == "" && strings.EqualFold(v.Primary, target) {
			progress(2, 2)
			return &engine.FailoverResult{Primary: target, Left: []string{}, Failed: []int{}}, nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			break
		}
	}
	if merr != nil {
		return nil, fmt.Errorf("Pacemaker did not do it: %w\nLook at the dashboard to see who the primary is.", merr)
	}
	return nil, fmt.Errorf("Pacemaker ended the move, but %s is not the primary. Look at the dashboard, and at sudo pcs status on a server of the cluster. %s", target, said)
}
