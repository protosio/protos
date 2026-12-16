package hostinit

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// StaticRoute describes an IPv4/IPv6 route parsed from DHCP Option 121 or planned
// for interface configuration. An invalid/zero Gateway indicates an on-link route.
type StaticRoute struct {
	Destination netip.Prefix
	Gateway     netip.Addr
}

// DHCPLease contains the parsed IPv4 configuration returned by a DHCPv4 server.
type DHCPLease struct {
	CIDR        string
	Gateway     string
	ServerID    string
	DNS         []string
	Routes      []StaticRoute
	LeaseTime   time.Duration
	RenewAfter  time.Duration
	RebindAfter time.Duration
}

// IP returns the bare IPv4 address from CIDR, or nil if invalid.
func (l DHCPLease) IP() net.IP {
	p, err := netip.ParsePrefix(strings.TrimSpace(l.CIDR))
	if err != nil || !p.Addr().Is4() {
		return nil
	}
	a := p.Addr().As4()
	return net.IPv4(a[0], a[1], a[2], a[3])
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
	// Parameter request list: Subnet Mask (1), Router (3), DNS (6),
	// Lease Time (51), Renewal T1 (58), Rebinding T2 (59), Classless Static Routes (121).
	pkt[i], pkt[i+1] = 55, 7
	pkt[i+2], pkt[i+3], pkt[i+4], pkt[i+5], pkt[i+6], pkt[i+7], pkt[i+8] = 1, 3, 6, 51, 58, 59, 121
	i += 9
	pkt[i] = 255 // END
	return pkt[:i+1]
}

// buildDHCPRenewPacket constructs an RFC 2131 §4.3.2 RENEWING or REBINDING DHCPREQUEST
// with ciaddr set to clientIP and without Options 50 or 54.
func buildDHCPRenewPacket(xid uint32, mac []byte, clientIP net.IP, broadcast bool) []byte {
	pkt := make([]byte, 300)
	pkt[0] = 1 // BOOTREQUEST
	pkt[1] = 1 // Ethernet
	pkt[2] = 6 // MAC len
	binary.BigEndian.PutUint32(pkt[4:8], xid)
	if broadcast {
		binary.BigEndian.PutUint16(pkt[10:12], 0x8000)
	}
	if ip4 := clientIP.To4(); ip4 != nil {
		copy(pkt[12:16], ip4) // ciaddr
	}
	copy(pkt[28:34], mac[:6])
	pkt[236], pkt[237], pkt[238], pkt[239] = 99, 130, 83, 99
	i := 240
	pkt[i], pkt[i+1], pkt[i+2] = 53, 1, 3 // DHCPREQUEST
	i += 3
	pkt[i], pkt[i+1] = 55, 7
	pkt[i+2], pkt[i+3], pkt[i+4], pkt[i+5], pkt[i+6], pkt[i+7], pkt[i+8] = 1, 3, 6, 51, 58, 59, 121
	i += 9
	pkt[i] = 255 // END
	return pkt[:i+1]
}

type parsedDHCP struct {
	msgType         byte
	yiaddr          net.IP
	serverID        net.IP
	mask            net.IP
	gw              net.IP
	dns             []string
	classlessRoutes []StaticRoute
	leaseSec        uint32
	t1Sec           uint32
	t2Sec           uint32
}

func parseDHCPPacket(pkt []byte, expectedXID uint32) parsedDHCP {
	var out parsedDHCP
	if len(pkt) < 244 || pkt[0] != 2 { // BOOTREPLY
		return out
	}
	if binary.BigEndian.Uint32(pkt[4:8]) != expectedXID {
		return out
	}
	if pkt[236] != 99 || pkt[237] != 130 || pkt[238] != 83 || pkt[239] != 99 {
		return out
	}
	out.yiaddr = net.IPv4(pkt[16], pkt[17], pkt[18], pkt[19])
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
				out.msgType = val[0]
			}
		case 1:
			if l == 4 {
				out.mask = append(net.IP(nil), val...)
			}
		case 3:
			if l >= 4 {
				out.gw = net.IPv4(val[0], val[1], val[2], val[3])
			}
		case 6:
			for j := 0; j+4 <= l; j += 4 {
				out.dns = append(out.dns, net.IPv4(val[j], val[j+1], val[j+2], val[j+3]).String())
			}
		case 51:
			if l == 4 {
				out.leaseSec = binary.BigEndian.Uint32(val)
			}
		case 54:
			if l == 4 {
				out.serverID = net.IPv4(val[0], val[1], val[2], val[3])
			}
		case 58:
			if l == 4 {
				out.t1Sec = binary.BigEndian.Uint32(val)
			}
		case 59:
			if l == 4 {
				out.t2Sec = binary.BigEndian.Uint32(val)
			}
		case 121:
			out.classlessRoutes = append(out.classlessRoutes, parseRFC3442Routes(val)...)
		}
		i += 2 + l
	}
	return out
}

func computeDHCPTimers(leaseSec, t1Sec, t2Sec uint32) (lease, renew, rebind time.Duration) {
	if leaseSec == 0 {
		leaseSec = 3600 // conservative 1h default if server omits Option 51
	}
	lease = time.Duration(leaseSec) * time.Second
	if t1Sec > 0 && t1Sec < leaseSec {
		renew = time.Duration(t1Sec) * time.Second
	} else {
		renew = lease / 2
	}
	if t2Sec > 0 && t2Sec < leaseSec && time.Duration(t2Sec)*time.Second > renew {
		rebind = time.Duration(t2Sec) * time.Second
	} else {
		rebind = (lease * 7) / 8
	}
	if renew < 30*time.Second && lease >= 60*time.Second {
		renew = 30 * time.Second
	}
	if rebind < renew {
		rebind = renew
	}
	return lease, renew, rebind
}

func leaseFromParsedACK(p parsedDHCP) DHCPLease {
	ones := 24
	if len(p.mask) == 4 {
		ones, _ = net.IPMask(p.mask).Size()
	}
	leaseDur, renewDur, rebindDur := computeDHCPTimers(p.leaseSec, p.t1Sec, p.t2Sec)
	lease := DHCPLease{
		CIDR:        fmt.Sprintf("%s/%d", p.yiaddr.String(), ones),
		DNS:         p.dns,
		Routes:      p.classlessRoutes,
		LeaseTime:   leaseDur,
		RenewAfter:  renewDur,
		RebindAfter: rebindDur,
	}
	if p.gw != nil {
		lease.Gateway = p.gw.String()
	}
	if p.serverID != nil {
		lease.ServerID = p.serverID.String()
	}
	return lease
}

// parseRFC3442Routes decodes DHCP Option 121 (Classless Static Routes) per RFC 3442.
func parseRFC3442Routes(data []byte) []StaticRoute {
	var routes []StaticRoute
	for i := 0; i < len(data); {
		prefixLen := int(data[i])
		i++
		if prefixLen > 32 {
			break
		}
		octets := (prefixLen + 7) / 8
		if i+octets+4 > len(data) {
			break
		}
		var dstBytes [4]byte
		copy(dstBytes[:octets], data[i:i+octets])
		i += octets
		var gwBytes [4]byte
		copy(gwBytes[:], data[i:i+4])
		i += 4

		dst := netip.PrefixFrom(netip.AddrFrom4(dstBytes), prefixLen).Masked()
		gw := netip.AddrFrom4(gwBytes)
		if gwBytes == ([4]byte{0, 0, 0, 0}) {
			gw = netip.Addr{}
		}
		routes = append(routes, StaticRoute{
			Destination: dst,
			Gateway:     gw,
		})
	}
	return routes
}

// planInterfaceRoutes orders and augments interface routes so off-subnet gateways
// (such as /32 routed cloud IPs on Scaleway, Hetzner, or GCP) always receive a
// link-scoped host route before any route referencing that gateway is installed.
func planInterfaceRoutes(ifacePrefix netip.Prefix, defaultGateway string, extraRoutes []StaticRoute) ([]StaticRoute, error) {
	var onLink []StaticRoute
	var viaGW []StaticRoute
	hasDefault := false

	for _, r := range extraRoutes {
		if !r.Destination.IsValid() {
			continue
		}
		if r.Destination.Bits() == 0 {
			hasDefault = true
		}
		if !r.Gateway.IsValid() {
			onLink = append(onLink, r)
		} else {
			viaGW = append(viaGW, r)
		}
	}

	if gwStr := strings.TrimSpace(defaultGateway); gwStr != "" && !hasDefault {
		gw, err := netip.ParseAddr(gwStr)
		if err != nil {
			return nil, fmt.Errorf("parse gateway %q: %w", gwStr, err)
		}
		zero := netip.PrefixFrom(netip.IPv4Unspecified(), 0)
		if gw.Is6() {
			zero = netip.PrefixFrom(netip.IPv6Unspecified(), 0)
		}
		viaGW = append(viaGW, StaticRoute{
			Destination: zero,
			Gateway:     gw,
		})
	}

	coveredOnLink := make(map[netip.Prefix]struct{}, len(onLink)+len(viaGW))
	planned := make([]StaticRoute, 0, len(onLink)+len(viaGW)*2)

	addOnLink := func(dst netip.Prefix) {
		dst = dst.Masked()
		if _, exists := coveredOnLink[dst]; exists {
			return
		}
		coveredOnLink[dst] = struct{}{}
		planned = append(planned, StaticRoute{Destination: dst})
	}

	// Install all explicit on-link routes first (e.g. Option 121 host routes).
	for _, r := range onLink {
		addOnLink(r.Destination)
	}

	// Ensure every gateway outside the assigned interface subnet has a link-scoped
	// host route (/32 or /128) so Linux does not reject the next-hop with ENETUNREACH.
	for _, r := range viaGW {
		if r.Gateway.IsValid() && !ifacePrefix.Contains(r.Gateway) {
			hostBits := 32
			if r.Gateway.Is6() {
				hostBits = 128
			}
			hostPrefix := netip.PrefixFrom(r.Gateway, hostBits)
			if !prefixCoveredBy(hostPrefix, coveredOnLink) {
				addOnLink(hostPrefix)
			}
		}
	}

	planned = append(planned, viaGW...)
	return planned, nil
}

func prefixCoveredBy(target netip.Prefix, set map[netip.Prefix]struct{}) bool {
	addr := target.Addr()
	for p := range set {
		if p.Contains(addr) && p.Bits() <= target.Bits() {
			return true
		}
	}
	return false
}
