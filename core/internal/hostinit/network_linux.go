//go:build linux

package hostinit

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// BootstrapNetwork brings up loopback and the primary Ethernet NIC using either
// static config from metadata or a minimal pure-Go DHCPv4 client.
func BootstrapNetwork(staticCfg *StaticNetConfig, logf func(string, ...any)) error {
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

	if err := setLinkUp(conn, target.Index); err != nil {
		return fmt.Errorf("set link %s up: %w", target.Attributes.Name, err)
	}

	if staticCfg != nil && staticCfg.Address != "" {
		if err := applyIPv4Config(conn, target.Index, staticCfg.Address, staticCfg.Gateway, staticCfg.DNS, nil); err != nil {
			return fmt.Errorf("apply static network on %s: %w", target.Attributes.Name, err)
		}
		logf("configured static network on %s (%s gw=%s)", target.Attributes.Name, staticCfg.Address, staticCfg.Gateway)
		return nil
	}

	// Best-effort DHCPv4 lease with RFC 2131 retransmission (handles slow link carrier / cloud DHCP).
	logf("requesting DHCPv4 lease on %s", target.Attributes.Name)
	lease, err := requestDHCPv4(target.Attributes.Name, target.Attributes.Address, 8*time.Second)
	if err != nil {
		logf("warn: DHCPv4 on %s failed (continuing offline/local): %v", target.Attributes.Name, err)
		return nil
	}
	if err := applyIPv4Config(conn, target.Index, lease.CIDR, lease.Gateway, lease.DNS, lease.Routes); err != nil {
		return fmt.Errorf("apply DHCPv4 on %s: %w", target.Attributes.Name, err)
	}
	logf("configured DHCPv4 on %s (%s gw=%s routes=%d)", target.Attributes.Name, lease.CIDR, lease.Gateway, len(lease.Routes))
	return nil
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
			msgType, yiaddr, srvID, _, _, _, _ := parseDHCPPacket(pkt, xid)
			if msgType == 2 && yiaddr != nil { // DHCPOFFER
				offeredIP = yiaddr
				serverID = srvID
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
			msgType, yiaddr, _, mask, gw, dns, routes := parseDHCPPacket(pkt, xid)
			if msgType == 5 && yiaddr != nil { // DHCPACK
				ones := 24
				if len(mask) == 4 {
					ones, _ = net.IPMask(mask).Size()
				}
				lease := DHCPLease{
					CIDR:   fmt.Sprintf("%s/%d", yiaddr.String(), ones),
					DNS:    dns,
					Routes: routes,
				}
				if gw != nil {
					lease.Gateway = gw.String()
				}
				return lease, nil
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
