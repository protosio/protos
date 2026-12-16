package hostinit

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// StaticRoute describes an IPv4/IPv6 route parsed from DHCP Option 121 or planned
// for interface configuration. An invalid/zero Gateway indicates an on-link route.
type StaticRoute struct {
	Destination netip.Prefix
	Gateway     netip.Addr
}

// DHCPLease contains the parsed IPv4 configuration returned by a DHCPv4 server.
type DHCPLease struct {
	CIDR    string
	Gateway string
	DNS     []string
	Routes  []StaticRoute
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
	// Parameter request list: Subnet Mask (1), Router (3), DNS (6), Classless Static Routes (121).
	pkt[i], pkt[i+1], pkt[i+2], pkt[i+3], pkt[i+4], pkt[i+5] = 55, 4, 1, 3, 6, 121
	i += 6
	pkt[i] = 255 // END
	return pkt[:i+1]
}

func parseDHCPPacket(pkt []byte, expectedXID uint32) (msgType byte, yiaddr, serverID, mask, gw net.IP, dns []string, classlessRoutes []StaticRoute) {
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
		case 121:
			classlessRoutes = append(classlessRoutes, parseRFC3442Routes(val)...)
		}
		i += 2 + l
	}
	return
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
