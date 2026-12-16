//go:build linux

package hostinit

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// BootstrapNetwork brings up loopback and the primary Ethernet NIC using either
// static config from metadata or pure-Go DHCPv4 (with background T1/T2 renewal)
// plus kernel IPv6 SLAAC (accept_ra=2 so RAs work even with IPv6 forwarding enabled).
func BootstrapNetwork(ctx context.Context, staticCfg *StaticNetConfig, logf func(string, ...any)) error {
	conn, err := rtnetlink.Dial(nil)
	if err != nil {
		return fmt.Errorf("rtnetlink dial: %w", err)
	}
	defer conn.Close()

	// Always bring up loopback.
	if err := bringUpLoopback(conn); err != nil {
		logf("warn: bring up loopback: %v", err)
	}

	links, err := conn.Link.List()
	if err != nil {
		return fmt.Errorf("list links: %w", err)
	}

	var target *rtnetlink.LinkMessage
	wantedName := ""
	if staticCfg != nil {
		wantedName = strings.TrimSpace(staticCfg.Interface)
	}

	for i := range links {
		l := &links[i]
		name := l.Attributes.Name
		if name == "lo" {
			continue
		}
		if wantedName != "" {
			if name == wantedName {
				target = l
				break
			}
			continue
		}
		if strings.HasPrefix(name, "eth") || strings.HasPrefix(name, "en") {
			target = l
			break
		}
	}

	if target == nil {
		logf("note: no ethernet interface found yet; skipping base NIC setup")
		return nil
	}

	ifaceName := target.Attributes.Name
	// Enable IPv6 SLAAC on the primary uplink even when net.ipv6.conf.all.forwarding=1.
	configureUplinkIPv6SLAAC(ifaceName, logf)

	if err := setLinkUp(conn, target.Index); err != nil {
		return fmt.Errorf("set link %s up: %w", ifaceName, err)
	}

	if staticCfg != nil && staticCfg.Address != "" {
		if err := applyIPv4Config(conn, target.Index, staticCfg.Address, staticCfg.Gateway, staticCfg.DNS, nil); err != nil {
			return fmt.Errorf("apply static network on %s: %w", ifaceName, err)
		}
		logf("configured static network on %s (%s gw=%s)", ifaceName, staticCfg.Address, staticCfg.Gateway)
		return nil
	}

	// Best-effort DHCPv4 lease with RFC 2131 retransmission (handles slow link carrier / cloud DHCP).
	logf("requesting DHCPv4 lease on %s", ifaceName)
	mac := append([]byte(nil), target.Attributes.Address...)
	lease, err := requestDHCPv4(ifaceName, mac, 8*time.Second)
	if err != nil {
		logf("warn: DHCPv4 on %s failed (checking IPv6 SLAAC): %v", ifaceName, err)
		if addrs := waitForGlobalIPv6(conn, target.Index, 3*time.Second); len(addrs) > 0 {
			logf("configured IPv6 SLAAC on %s (%s)", ifaceName, strings.Join(addrs, ", "))
			ensureIPv6FallbackDNS()
		}
		return nil
	}
	if err := applyIPv4Config(conn, target.Index, lease.CIDR, lease.Gateway, lease.DNS, lease.Routes); err != nil {
		return fmt.Errorf("apply DHCPv4 on %s: %w", ifaceName, err)
	}
	logf("configured DHCPv4 on %s (%s gw=%s lease=%s renew=%s routes=%d)",
		ifaceName, lease.CIDR, lease.Gateway, lease.LeaseTime, lease.RenewAfter, len(lease.Routes))

	// Check for dual-stack IPv6 SLAAC without slowing down IPv4-only boots.
	if addrs := listGlobalIPv6(conn, target.Index); len(addrs) > 0 {
		logf("configured IPv6 SLAAC on %s (%s)", ifaceName, strings.Join(addrs, ", "))
	} else {
		go watchInitialIPv6SLAAC(ctx, ifaceName, target.Index, 6*time.Second, logf)
	}

	if ctx != nil {
		go runDHCPv4RenewalLoop(ctx, ifaceName, target.Index, mac, lease, logf)
	}
	return nil
}

func configureUplinkIPv6SLAAC(ifaceName string, logf func(string, ...any)) {
	base := filepath.Join("/proc/sys/net/ipv6/conf", ifaceName)
	settings := []struct {
		key string
		val string
	}{
		{"disable_ipv6", "0"},
		{"accept_ra", "2"}, // Accept Router Advertisements even with forwarding=1
		{"autoconf", "1"},
		{"accept_ra_defrtr", "1"},
		{"accept_ra_pinfo", "1"},
	}
	for _, s := range settings {
		p := filepath.Join(base, s.key)
		if err := os.WriteFile(p, []byte(s.val), 0644); err != nil && !os.IsNotExist(err) {
			logf("note: ipv6 sysctl %s/%s=%s skipped: %v", ifaceName, s.key, s.val, err)
		}
	}
}

func listGlobalIPv6(conn *rtnetlink.Conn, ifIndex uint32) []string {
	addrs, err := conn.Address.List()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if a.Index != ifIndex || a.Family != unix.AF_INET6 || a.Attributes == nil || len(a.Attributes.Address) != 16 {
			continue
		}
		ip, ok := netip.AddrFromSlice(a.Attributes.Address)
		if !ok || ip.IsLinkLocalUnicast() || ip.IsLoopback() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		out = append(out, fmt.Sprintf("%s/%d", ip.String(), a.PrefixLength))
	}
	return out
}

func waitForGlobalIPv6(conn *rtnetlink.Conn, ifIndex uint32, timeout time.Duration) []string {
	deadline := time.Now().Add(timeout)
	for {
		if addrs := listGlobalIPv6(conn, ifIndex); len(addrs) > 0 {
			return addrs
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func watchInitialIPv6SLAAC(ctx context.Context, ifaceName string, ifIndex uint32, timeout time.Duration, logf func(string, ...any)) {
	conn, err := rtnetlink.Dial(nil)
	if err != nil {
		return
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if addrs := listGlobalIPv6(conn, ifIndex); len(addrs) > 0 {
			logf("configured IPv6 SLAAC on %s (%s)", ifaceName, strings.Join(addrs, ", "))
			return
		}
		time.Sleep(400 * time.Millisecond)
	}
}

func ensureIPv6FallbackDNS() {
	existing, _ := os.ReadFile("/run/resolv.conf")
	if strings.Contains(string(existing), ":") {
		return
	}
	content := strings.TrimSpace(string(existing))
	if content != "" {
		content += "\n"
	}
	content += "nameserver 2606:4700:4700::1111\nnameserver 2001:4860:4860::8888\n"
	_ = os.WriteFile("/run/resolv.conf", []byte(content), 0644)
}

func runDHCPv4RenewalLoop(ctx context.Context, ifaceName string, ifIndex uint32, mac []byte, lease DHCPLease, logf func(string, ...any)) {
	for {
		wait := lease.RenewAfter
		if wait <= 0 {
			wait = 30 * time.Minute
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		// Renewing (unicast to serverID) -> Rebinding (broadcast) -> Fresh DISCOVER fallback.
		newLease, err := renewDHCPv4(ifaceName, mac, lease, 10*time.Second)
		if err != nil {
			logf("warn: DHCPv4 unicast renew on %s failed (%v); retrying full DHCPv4", ifaceName, err)
			newLease, err = requestDHCPv4(ifaceName, mac, 10*time.Second)
		}
		if err != nil {
			logf("warn: DHCPv4 renewal on %s failed: %v (retrying in 30s)", ifaceName, err)
			retry := time.NewTimer(30 * time.Second)
			select {
			case <-ctx.Done():
				retry.Stop()
				return
			case <-retry.C:
			}
			continue
		}

		conn, err := rtnetlink.Dial(nil)
		if err != nil {
			logf("warn: rtnetlink dial during DHCPv4 renew: %v", err)
			lease = newLease
			continue
		}
		if err := applyIPv4Config(conn, ifIndex, newLease.CIDR, newLease.Gateway, newLease.DNS, newLease.Routes); err != nil {
			logf("warn: apply renewed DHCPv4 lease on %s: %v", ifaceName, err)
		} else {
			logf("renewed DHCPv4 lease on %s (%s gw=%s lease=%s)", ifaceName, newLease.CIDR, newLease.Gateway, newLease.LeaseTime)
		}
		conn.Close()
		lease = newLease
	}
}

func renewDHCPv4(ifaceName string, mac []byte, current DHCPLease, timeout time.Duration) (DHCPLease, error) {
	clientIP := current.IP()
	if clientIP == nil {
		return DHCPLease{}, fmt.Errorf("invalid current lease IP %q", current.CIDR)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.IPPROTO_UDP)
	if err != nil {
		return DHCPLease{}, err
	}
	defer unix.Close(fd)

	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_BROADCAST, 1)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
	if err := unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifaceName); err != nil {
		return DHCPLease{}, fmt.Errorf("SO_BINDTODEVICE(%s): %w", ifaceName, err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Port: 68}); err != nil {
		return DHCPLease{}, fmt.Errorf("bind :68: %w", err)
	}

	var xidBytes [4]byte
	if n, rErr := unix.Getrandom(xidBytes[:], unix.GRND_NONBLOCK); rErr != nil || n != 4 {
		binary.BigEndian.PutUint32(xidBytes[:], uint32(time.Now().UnixNano()))
	}
	xid := binary.BigEndian.Uint32(xidBytes[:])

	// Try unicast to serverID first (RFC 2131 RENEWING), then broadcast (REBINDING).
	dests := []struct {
		addr      unix.SockaddrInet4
		broadcast bool
	}{}
	if srvIP := net.ParseIP(strings.TrimSpace(current.ServerID)).To4(); srvIP != nil {
		var dst [4]byte
		copy(dst[:], srvIP)
		dests = append(dests, struct {
			addr      unix.SockaddrInet4
			broadcast bool
		}{addr: unix.SockaddrInet4{Port: 67, Addr: dst}, broadcast: false})
	}
	dests = append(dests, struct {
		addr      unix.SockaddrInet4
		broadcast bool
	}{addr: unix.SockaddrInet4{Port: 67, Addr: [4]byte{255, 255, 255, 255}}, broadcast: true})

	perDest := timeout / time.Duration(len(dests))
	for _, d := range dests {
		pkt := buildDHCPRenewPacket(xid, mac, clientIP, d.broadcast)
		deadline := time.Now().Add(perDest)
		for time.Now().Before(deadline) {
			if err := unix.Sendto(fd, pkt, 0, &d.addr); err != nil && err != unix.EAGAIN {
				break
			}
			stepDeadline := time.Now().Add(800 * time.Millisecond)
			if stepDeadline.After(deadline) {
				stepDeadline = deadline
			}
			for time.Now().Before(stepDeadline) {
				resp, err := recvWithDeadline(fd, stepDeadline)
				if err != nil {
					break
				}
				parsed := parseDHCPPacket(resp, xid)
				if parsed.msgType == 5 && parsed.yiaddr != nil {
					return leaseFromParsedACK(parsed), nil
				}
				if parsed.msgType == 6 { // DHCPNAK
					return DHCPLease{}, fmt.Errorf("received DHCPNAK during renew")
				}
			}
		}
	}
	return DHCPLease{}, fmt.Errorf("no DHCPACK received for renew")
}

func bringUpLoopback(conn *rtnetlink.Conn) error {
	links, err := conn.Link.List()
	if err != nil {
		return err
	}
	for _, l := range links {
		if l.Attributes.Name == "lo" {
			return setLinkUp(conn, l.Index)
		}
	}
	return nil
}

func setLinkUp(conn *rtnetlink.Conn, index uint32) error {
	return conn.Link.Set(&rtnetlink.LinkMessage{
		Family: unix.AF_UNSPEC,
		Index:  index,
		Flags:  unix.IFF_UP,
		Change: unix.IFF_UP,
	})
}

func applyIPv4Config(conn *rtnetlink.Conn, ifIndex uint32, cidr string, gateway string, dns []string, extraRoutes []StaticRoute) error {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return fmt.Errorf("parse CIDR %q: %w", cidr, err)
	}
	addr := prefix.Addr()
	family := uint8(unix.AF_INET)
	if addr.Is6() {
		family = unix.AF_INET6
	}
	addrMsg := &rtnetlink.AddressMessage{
		Family:       family,
		PrefixLength: uint8(prefix.Bits()),
		Scope:        unix.RT_SCOPE_UNIVERSE,
		Index:        ifIndex,
		Attributes: &rtnetlink.AddressAttributes{
			Address: addr.AsSlice(),
			Local:   addr.AsSlice(),
		},
	}
	if err = conn.Address.New(addrMsg); err != nil && !strings.Contains(err.Error(), "file exists") {
		return fmt.Errorf("add address %s: %w", cidr, err)
	}

	routes, err := planInterfaceRoutes(prefix, gateway, extraRoutes)
	if err != nil {
		return err
	}
	for _, r := range routes {
		if err := installRoute(conn, ifIndex, r); err != nil {
			return err
		}
	}

	if len(dns) > 0 {
		var sb strings.Builder
		for _, srv := range dns {
			srv = strings.TrimSpace(srv)
			if srv != "" {
				sb.WriteString("nameserver ")
				sb.WriteString(srv)
				sb.WriteByte('\n')
			}
		}
		_ = os.WriteFile("/run/resolv.conf", []byte(sb.String()), 0644)
	}
	return nil
}

func installRoute(conn *rtnetlink.Conn, ifIndex uint32, route StaticRoute) error {
	routeFamily := uint8(unix.AF_INET)
	if route.Destination.Addr().Is6() || (route.Gateway.IsValid() && route.Gateway.Is6()) {
		routeFamily = unix.AF_INET6
	}
	msg := &rtnetlink.RouteMessage{
		Family:    routeFamily,
		DstLength: uint8(route.Destination.Bits()),
		Table:     unix.RT_TABLE_MAIN,
		Protocol:  unix.RTPROT_BOOT,
		Type:      unix.RTN_UNICAST,
		Attributes: rtnetlink.RouteAttributes{
			OutIface: ifIndex,
		},
	}
	if route.Destination.Bits() > 0 {
		msg.Attributes.Dst = route.Destination.Masked().Addr().AsSlice()
	}
	if route.Gateway.IsValid() {
		msg.Scope = unix.RT_SCOPE_UNIVERSE
		msg.Attributes.Gateway = route.Gateway.AsSlice()
	} else {
		msg.Scope = unix.RT_SCOPE_LINK
	}
	if err := conn.Route.Replace(msg); err != nil {
		if route.Gateway.IsValid() {
			return fmt.Errorf("add route %s via %s: %w", route.Destination, route.Gateway, err)
		}
		return fmt.Errorf("add on-link route %s: %w", route.Destination, err)
	}
	return nil
}

// requestDHCPv4 performs a minimal RFC 2131 DISCOVER -> OFFER -> REQUEST -> ACK exchange
// bound to ifaceName using SO_BINDTODEVICE so it works before the interface has an IP.
func requestDHCPv4(ifaceName string, mac []byte, timeout time.Duration) (DHCPLease, error) {
	if len(mac) < 6 {
		return DHCPLease{}, fmt.Errorf("interface %s has invalid MAC length %d", ifaceName, len(mac))
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.IPPROTO_UDP)
	if err != nil {
		return DHCPLease{}, err
	}
	defer unix.Close(fd)

	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_BROADCAST, 1)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
	if err := unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifaceName); err != nil {
		return DHCPLease{}, fmt.Errorf("SO_BINDTODEVICE(%s): %w", ifaceName, err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Port: 68}); err != nil {
		return DHCPLease{}, fmt.Errorf("bind :68: %w", err)
	}

	var xidBytes [4]byte
	if n, rErr := unix.Getrandom(xidBytes[:], unix.GRND_NONBLOCK); rErr != nil || n != 4 {
		binary.BigEndian.PutUint32(xidBytes[:], uint32(time.Now().UnixNano()))
	}
	xid := binary.BigEndian.Uint32(xidBytes[:])

	bcast := &unix.SockaddrInet4{Port: 67, Addr: [4]byte{255, 255, 255, 255}}
	discover := buildDHCPPacket(1, xid, mac, nil, nil) // DHCPDISCOVER

	deadline := time.Now().Add(timeout)
	var offeredIP, serverID net.IP
	for time.Now().Before(deadline) {
		if err := unix.Sendto(fd, discover, 0, bcast); err != nil {
			if err != unix.ENETDOWN && err != unix.EAGAIN {
				return DHCPLease{}, fmt.Errorf("send DHCPDISCOVER: %w", err)
			}
		}
		stepDeadline := time.Now().Add(600 * time.Millisecond)
		if stepDeadline.After(deadline) {
			stepDeadline = deadline
		}
		for time.Now().Before(stepDeadline) {
			pkt, err := recvWithDeadline(fd, stepDeadline)
			if err != nil {
				break
			}
			parsed := parseDHCPPacket(pkt, xid)
			if parsed.msgType == 2 && parsed.yiaddr != nil { // DHCPOFFER
				offeredIP = parsed.yiaddr
				serverID = parsed.serverID
				break
			}
		}
		if offeredIP != nil {
			break
		}
	}
	if offeredIP == nil {
		return DHCPLease{}, fmt.Errorf("no DHCPOFFER received")
	}

	req := buildDHCPPacket(3, xid, mac, offeredIP, serverID) // DHCPREQUEST
	for time.Now().Before(deadline) {
		if err := unix.Sendto(fd, req, 0, bcast); err != nil {
			if err != unix.ENETDOWN && err != unix.EAGAIN {
				return DHCPLease{}, fmt.Errorf("send DHCPREQUEST: %w", err)
			}
		}
		stepDeadline := time.Now().Add(600 * time.Millisecond)
		if stepDeadline.After(deadline) {
			stepDeadline = deadline
		}
		for time.Now().Before(stepDeadline) {
			pkt, err := recvWithDeadline(fd, stepDeadline)
			if err != nil {
				break
			}
			parsed := parseDHCPPacket(pkt, xid)
			if parsed.msgType == 5 && parsed.yiaddr != nil { // DHCPACK
				if parsed.serverID == nil {
					parsed.serverID = serverID
				}
				return leaseFromParsedACK(parsed), nil
			}
		}
	}
	return DHCPLease{}, fmt.Errorf("no DHCPACK received")
}

func recvWithDeadline(fd int, deadline time.Time) ([]byte, error) {
	buf := make([]byte, 1500)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, fmt.Errorf("timeout")
		}
		pollMs := int(rem.Milliseconds())
		if pollMs > 250 {
			pollMs = 250
		}
		if pollMs < 1 {
			pollMs = 1
		}
		pfds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(pfds, pollMs)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return nil, err
		}
		if n == 0 {
			continue
		}
		r, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			if err == unix.EAGAIN || err == unix.EWOULDBLOCK || err == unix.EINTR {
				continue
			}
			return nil, err
		}
		return buf[:r], nil
	}
}
