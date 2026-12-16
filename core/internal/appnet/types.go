package appnet

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/protosio/protos/internal/pcrypto"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const (
	DefaultNetNSRoot = "/run/protos/netns"
	AppIfaceName     = "prts0"
	WGRouterIface    = "wg0"
	WGRouterVethName = "vwg0"
	DefaultAppMTU    = 1360
	PortRangeStart   = 20000
	PortRangeSpan    = 10000

	// Deterministic link-local addresses on the point-to-point veth between
	// netns-wg-<app> and netns-app-<app>.
	RouterLinkLocalIPv6 = "fe80::7072:6f74:6f73"
	AppLinkLocalIPv6    = "fe80::7072:6f74:6f72"
)

// AppNetwork describes an active Option-A per-app WireGuard network.
type AppNetwork struct {
	AppID        string      `json:"app_id"`
	IPv6         netip.Addr  `json:"ipv6"`
	WGPublicKey  wgtypes.Key `json:"wg_public_key"`
	ListenPort   int         `json:"listen_port"`
	WGNetNSPath  string      `json:"wg_netns_path"`
	AppNetNSPath string      `json:"app_netns_path"`
}

// PeerSpec defines one authorized WireGuard peer for an application's wg0 interface.
type PeerSpec struct {
	PublicKey   wgtypes.Key
	AllowedIPs  []netip.Prefix
	Endpoint    string
	Keepalive   time.Duration
}

// PeerStats summarizes live WireGuard counters for verification and diagnostics.
type PeerStats struct {
	PublicKey       wgtypes.Key
	Endpoint        string
	AllowedIPs      []string
	LastHandshake   time.Time
	ReceiveBytes    int64
	TransmitBytes   int64
}

// NetworkStats summarizes an application's private WireGuard router state.
type NetworkStats struct {
	AppID      string
	ListenPort int
	PublicKey  wgtypes.Key
	Peers      []PeerStats
}

// PreferredPort deterministically maps an appID into [PortRangeStart, PortRangeStart+PortRangeSpan).
func PreferredPort(appID string) int {
	sum := sha256.Sum256([]byte("protos-app-wg-port:" + strings.TrimSpace(appID)))
	offset := int(binary.BigEndian.Uint32(sum[:4]) % PortRangeSpan)
	return PortRangeStart + offset
}

// SanitizeNSName returns a safe short filename token for /run/protos/netns/.
func SanitizeNSName(prefix, appID string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, r := range strings.TrimSpace(appID) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := b.String()
	if len(s) > 48 {
		sum := sha256.Sum256([]byte(appID))
		s = fmt.Sprintf("%s%x", prefix, sum[:8])
	}
	return s
}

// ShortTempIfaceName returns a <=15-char Linux interface name for temporary creation in root netns.
func ShortTempIfaceName(prefix, appID string) string {
	sum := sha256.Sum256([]byte(appID))
	maxHex := 15 - len(prefix)
	if maxHex < 4 {
		maxHex = 4
	}
	hexPart := fmt.Sprintf("%x", sum[:])
	if len(hexPart) > maxHex {
		hexPart = hexPart[:maxHex]
	}
	return prefix + hexPart
}

// IdentityFromKey builds the deterministic IPv6 and WireGuard public key from an app's pcrypto.Key.
func IdentityFromKey(key *pcrypto.Key) (netip.Addr, wgtypes.Key, error) {
	if key == nil {
		return netip.Addr{}, wgtypes.Key{}, fmt.Errorf("app key is nil")
	}
	ipv6 := key.IPv6Address()
	if !ipv6.IsValid() || !ipv6.Is6() {
		return netip.Addr{}, wgtypes.Key{}, fmt.Errorf("failed to derive valid IPv6 address from app key")
	}
	return ipv6, key.PublicWG(), nil
}
