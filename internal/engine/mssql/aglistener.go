package mssql

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

var agListenerName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ListenerChoices implements engine.ListenerMaker.
func (s *server) ListenerChoices(ctx context.Context, group string) (*engine.ListenerChoices, error) {
	g, err := s.Availability(ctx, group)
	if err != nil {
		return nil, err
	}
	if err := agOnPrimary(g); err != nil {
		return nil, err
	}
	x := &engine.ListenerChoices{Primary: g.Server, Cluster: g.Cluster, Networks: []engine.ListenerAddress{}}
	if x.Exists, err = s.lines(ctx, ", ", agListenersOf, group); err != nil || g.Cluster != "wsfc" {
		return x, err
	}
	err = s.each(ctx, "", `SELECT DISTINCT network_subnet_ip, COALESCE(network_subnet_ipv4_mask, '') FROM sys.dm_hadr_cluster_networks WHERE is_ipv4 = 1 ORDER BY 1`, nil, func(scan func(...any) error) error {
		var a engine.ListenerAddress
		err := scan(&a.IP, &a.Mask)
		x.Networks = append(x.Networks, a)
		return err
	})
	return x, err
}

// maskBits is the length of a mask like 255.255.255.0, or -1.
func maskBits(mask string) int {
	a, err := netip.ParseAddr(mask)
	if err != nil || !a.Is4() {
		return -1
	}
	b := a.As4()
	v := ^binary.BigEndian.Uint32(b[:]) // ones only at the end
	if v&(v+1) != 0 {
		return -1
	}
	n := 32
	for ; v != 0; v >>= 1 {
		n--
	}
	return n
}

// listenerSQL checks n and writes the command.
func listenerSQL(x *engine.ListenerChoices, n engine.NewListener) (string, []string, error) {
	switch {
	case x.Exists != "":
		return "", nil, fmt.Errorf("The group has a listener already: %s.", x.Exists)
	case x.Cluster == "external":
		return "", nil, errors.New("Pacemaker manages this group, so the address of the listener belongs to the cluster too. Make both as its documentation says.")
	case !agListenerName.MatchString(n.Name):
		return "", nil, errors.New("The name is a DNS name without a domain: up to 63 letters, digits and hyphens.")
	case strings.EqualFold(n.Name, x.Primary):
		return "", nil, errors.New("The listener needs its own name, not that of a server.")
	case n.Port < 1 || n.Port > 65535:
		return "", nil, errors.New("The port is a number from 1 to 65535.")
	case len(n.Addresses) == 0:
		return "", nil, errors.New("Give the listener an IP address.")
	}
	seen, used := map[netip.Addr]bool{}, map[netip.Prefix]bool{}
	var ips []string
	for _, a := range n.Addresses {
		ip, err := netip.ParseAddr(strings.TrimSpace(a.IP))
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsMulticast() || ip.IsLoopback() || ip.IsUnspecified() {
			return "", nil, fmt.Errorf("%q is not an IP address a listener can have.", a.IP)
		}
		if seen[ip] {
			return "", nil, fmt.Errorf("%s is there twice.", ip)
		}
		seen[ip] = true
		if ip.Is6() {
			ips = append(ips, "("+nstr(ip.String())+")")
			continue
		}
		bits := maskBits(strings.TrimSpace(a.Mask))
		if bits < 1 {
			return "", nil, fmt.Errorf("%s: the mask is not right. An example: 255.255.255.0", ip)
		}
		if bits < 31 {
			net := netip.PrefixFrom(ip, bits).Masked()
			b := net.Addr().As4()
			last := binary.BigEndian.Uint32(b[:]) | (1<<(32-bits) - 1)
			i4 := ip.As4()
			if v := binary.BigEndian.Uint32(i4[:]); net.Addr() == ip || v == last {
				return "", nil, fmt.Errorf("%s is the address of the network itself, not of a machine in it.", ip)
			}
		}
		if len(x.Networks) > 0 {
			var in netip.Prefix
			var have []string
			for _, w := range x.Networks {
				at, err := netip.ParseAddr(w.IP)
				if b := maskBits(w.Mask); err == nil && b > 0 {
					p := netip.PrefixFrom(at, b).Masked()
					have = append(have, p.String())
					if p.Contains(ip) && b == bits {
						in = p
					}
				}
			}
			switch {
			case len(have) > 0 && !in.IsValid():
				return "", nil, fmt.Errorf("%s with this mask is in no network of the cluster. It has %s.", ip, strings.Join(have, ", "))
			case in.IsValid() && used[in]:
				return "", nil, fmt.Errorf("Two addresses are in the network %s. A listener takes one for each.", in)
			}
			used[in] = true
		}
		ips = append(ips, "("+nstr(ip.String())+", "+nstr(strings.TrimSpace(a.Mask))+")")
	}
	warnings := []string{"No other machine may have the address now, nor get it from DHCP later. This cannot be checked from here."}
	if len(n.Name) > 15 {
		warnings = append(warnings, "Only the first 15 characters of the name are used by old clients, so they must differ from every other name in the network.")
	}
	if x.Cluster == "none" {
		warnings = append(warnings, "Without a cluster the name and the address do not move to another server in a failover, and nothing puts the name in DNS. The address has to be one of "+x.Primary+".")
	}
	return agSQL(n.Group, fmt.Sprintf("ADD LISTENER %s (WITH IP (%s), PORT = %d)", nstr(n.Name), strings.Join(ips, ", "), n.Port)), warnings, nil
}

func (s *server) listenerScript(ctx context.Context, n engine.NewListener) (script, sql string, x *engine.ListenerChoices, warnings []string, err error) {
	if x, err = s.ListenerChoices(ctx, n.Group); err != nil {
		return
	}
	if sql, warnings, err = listenerSQL(x, n); err == nil {
		script = fmt.Sprintf("-- Listener of %s. Runs on %s, the primary.\n%s;\n", oneLine(n.Group), oneLine(x.Primary), sql)
	}
	return
}

// ListenerScript implements engine.ListenerMaker.
func (s *server) ListenerScript(ctx context.Context, n engine.NewListener) (string, []string, error) {
	script, _, _, warnings, err := s.listenerScript(ctx, n)
	return script, warnings, err
}

// AddListener implements engine.ListenerMaker.
func (s *server) AddListener(ctx context.Context, n engine.NewListener, script string) error {
	now, sql, x, _, err := s.listenerScript(ctx, n)
	if err != nil {
		return err
	}
	if now != script {
		return errors.New("The group was changed meanwhile, and the script with it. Look at it again.")
	}
	if err := s.agExec(ctx, sql); err != nil {
		if x.Cluster == "wsfc" {
			return fmt.Errorf("%w\nIf the cluster could not make the name: its own computer account needs the right to create computer objects in its folder of Active Directory, and %s must not be there already.", err, n.Name)
		}
		return err
	}
	state := ""
	for end := time.Now().Add(time.Minute); ; time.Sleep(500 * time.Millisecond) {
		// In several networks only the address in that of the primary is online.
		state, err = s.lines(ctx, ", ", `SELECT i.state_desc FROM sys.availability_groups AS g JOIN sys.availability_group_listeners AS l ON l.group_id = g.group_id
  JOIN sys.availability_group_listener_ip_addresses AS i ON i.listener_id = l.listener_id WHERE g.name = @p1`, n.Group)
		if err == nil {
			for _, one := range strings.Split(state, ", ") {
				if one == "ONLINE" {
					return nil
				}
			}
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return fmt.Errorf("The listener is made, but it is not online after a minute (%s). Look at the cluster and at the error log of %s. Do not add it again.", strings.ToLower(state), x.Primary)
		}
	}
}
