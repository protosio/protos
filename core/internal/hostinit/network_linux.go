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
		if err := applyIPv4Config(conn, target.Index, staticCfg.Address, staticCfg.Gateway, staticCfg.DNS); err != nil {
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
	if err := applyIPv4Config(conn, target.Index, lease.CIDR, lease.Gateway, lease.DNS); err != nil {
		return fmt.Errorf("apply DHCPv4 on %s: %w", target.Attributes.Name, err)
	}
	logf("configured DHCPv4 on %s (%s gw=%s)", target.Attributes.Name, lease.CIDR, lease.Gateway)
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

func applyIPv4Config(conn *rtnetlink.Conn, ifIndex uint32, cidr string, gateway string, dns []string) error {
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

	if gwStr := strings.TrimSpace(gateway); gwStr != "" {
		gw, err := netip.ParseAddr(gwStr)
		if err != nil {
			return fmt.Errorf("parse gateway %q: %w", gwStr, err)
		}
		routeFamily := uint8(unix.AF_INET)
		if gw.Is6() {
			routeFamily = unix.AF_INET6
		}
		err = conn.Route.Replace(&rtnetlink.RouteMessage{
			Family:   routeFamily,
			Table:    unix.RT_TABLE_MAIN,
			Protocol: unix.RTPROT_BOOT,
			Scope:    unix.RT_SCOPE_UNIVERSE,
			Type:     unix.RTN_UNICAST,
			Attributes: rtnetlink.RouteAttributes{
				Gateway:  gw.AsSlice(),
				OutIface: ifIndex,
			},
		})
		if err != nil {
			return fmt.Errorf("add default route via %s: %w", gwStr, err)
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

type dhcpLease struct {
	CIDR    string
	Gateway string
	DNS     []string
}

// requestDHCPv4 performs a minimal RFC 2131 DISCOVER -> OFFER -> REQUEST -> ACK exchange
// bound to ifaceName using SO_BINDTODEVICE so it works before the interface has an IP.
func requestDHCPv4(ifaceName string, mac []byte, timeout time.Duration) (dhcpLease, error) {
	if len(mac) < 6 {
		return dhcpLease{}, fmt.Errorf("interface %s has invalid MAC length %d", ifaceName, len(mac))
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.IPPROTO_UDP)
	if err != nil {
		return dhcpLease{}, err
	}
	defer unix.Close(fd)

	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_BROADCAST, 1)
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
	if err := unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifaceName); err != nil {
		return dhcpLease{}, fmt.Errorf("SO_BINDTODEVICE(%s): %w", ifaceName, err)
	}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Port: 68}); err != nil {
		return dhcpLease{}, fmt.Errorf("bind :68: %w", err)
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
				return dhcpLease{}, fmt.Errorf("send DHCPDISCOVER: %w", err)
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
			msgType, yiaddr, srvID, _, _, _ := parseDHCPPacket(pkt, xid)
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
		return dhcpLease{}, fmt.Errorf("no DHCPOFFER received")
	}

	req := buildDHCPPacket(3, xid, mac, offeredIP, serverID) // DHCPREQUEST
	for time.Now().Before(deadline) {
		if err := unix.Sendto(fd, req, 0, bcast); err != nil {
			if err != unix.ENETDOWN && err != unix.EAGAIN {
				return dhcpLease{}, fmt.Errorf("send DHCPREQUEST: %w", err)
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
			msgType, yiaddr, _, mask, gw, dns := parseDHCPPacket(pkt, xid)
			if msgType == 5 && yiaddr != nil { // DHCPACK
				ones := 24
				if len(mask) == 4 {
					ones, _ = net.IPMask(mask).Size()
				}
				lease := dhcpLease{
					CIDR: fmt.Sprintf("%s/%d", yiaddr.String(), ones),
					DNS:  dns,
				}
				if gw != nil {
					lease.Gateway = gw.String()
				}
				return lease, nil
			}
		}
	}
	return dhcpLease{}, fmt.Errorf("no DHCPACK received")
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

func buildDHCPPacket(msgType byte, xid uint32, mac []byte, reqIP net.IP, serverID net.IP) []byte {
	pkt := make([]byte, 300)
	pkt[0] = 1 // BOOTREQUEST
	pkt[1] = 1 // Ethernet
	pkt[2] = 6 // MAC len
	binary.BigEndian.PutUint32(pkt[4:8], xid)
	binary.BigEndian.PutUint16(pkt[10:12], 0x8000) // Broadcast flag
	copy(pkt[28:34], mac[:6])
	// Magic cookie 99.130.83.99
	pkt[236], pkt[237], pkt[238], pkt[239] = 99, 130, 83, 99
	i := 240
	pkt[i], pkt[i+1], pkt[i+2] = 53, 1, msgType
	i += 3
	if reqIP != nil {
		ip4 := reqIP.To4()
		pkt[i], pkt[i+1] = 50, 4
		copy(pkt[i+2:i+6], ip4)
		i += 6
	}
	if serverID != nil {
		ip4 := serverID.To4()
		pkt[i], pkt[i+1] = 54, 4
		copy(pkt[i+2:i+6], ip4)
		i += 6
	}
	// Parameter request list: Subnet Mask (1), Router (3), DNS (6)
	pkt[i], pkt[i+1], pkt[i+2], pkt[i+3], pkt[i+4] = 55, 3, 1, 3, 6
	i += 5
	pkt[i] = 255 // END
	return pkt[:i+1]
}

func parseDHCPPacket(pkt []byte, expectedXID uint32) (msgType byte, yiaddr, serverID, mask, gw net.IP, dns []string) {
	if len(pkt) < 244 || pkt[0] != 2 { // BOOTREPLY
		return
	}
	if binary.BigEndian.Uint32(pkt[4:8]) != expectedXID {
		return
	}
	if pkt[236] != 99 || pkt[237] != 130 || pkt[238] != 83 || pkt[239] != 99 {
		return
	}
	yiaddr = net.IPv4(pkt[16], pkt[17], pkt[18], pkt[19])
	for i := 240; i < len(pkt); {
		opt := pkt[i]
		if opt == 255 {
			break
		}
		if opt == 0 {
			i++
			continue
		}
		if i+1 >= len(pkt) {
			break
		}
		l := int(pkt[i+1])
		if i+2+l > len(pkt) {
			break
		}
		val := pkt[i+2 : i+2+l]
		switch opt {
		case 53:
			if l >= 1 {
				msgType = val[0]
			}
		case 1:
			if l == 4 {
				mask = append(net.IP(nil), val...)
			}
		case 3:
			if l >= 4 {
				gw = net.IPv4(val[0], val[1], val[2], val[3])
			}
		case 6:
			for j := 0; j+4 <= l; j += 4 {
				dns = append(dns, net.IPv4(val[j], val[j+1], val[j+2], val[j+3]).String())
			}
		case 54:
			if l == 4 {
				serverID = net.IPv4(val[0], val[1], val[2], val[3])
			}
		}
		i += 2 + l
	}
	return
}
