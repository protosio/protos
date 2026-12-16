//go:build linux

package appnet

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/protosio/protos/internal/pcrypto"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Manager owns Option-A per-app isolated WireGuard router + app sandbox network namespaces.
type Manager struct {
	mu       sync.Mutex
	netNSRoot string
}

// NewManager creates an Option-A per-app WireGuard network manager.
func NewManager(netNSRoot string) *Manager {
	if strings.TrimSpace(netNSRoot) == "" {
		netNSRoot = DefaultNetNSRoot
	}
	return &Manager{netNSRoot: netNSRoot}
}

// EnsureAppNetwork creates (or reconciles) the pair of isolated network namespaces for appID:
//   - wg-<appID>: holds kernel wg0 (outer UDP socket bound in root netns) + vwg0 point-to-point veth
//   - app-<appID>: holds lo + prts0 point-to-point veth carrying app's key-derived IPv6/128
//
// There is no shared L2 bridge, no host NIC exposure, and no WireGuard key visibility inside app-<appID>.
func (m *Manager) EnsureAppNetwork(appID string, key *pcrypto.Key, requestedPort int) (AppNetwork, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if strings.TrimSpace(appID) == "" {
		return AppNetwork{}, fmt.Errorf("appID is empty")
	}
	appIPv6, wgPub, err := IdentityFromKey(key)
	if err != nil {
		return AppNetwork{}, err
	}

	if err := os.MkdirAll(m.netNSRoot, 0700); err != nil {
		return AppNetwork{}, fmt.Errorf("mkdir %s: %w", m.netNSRoot, err)
	}

	wgNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("wg-", appID))
	appNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("app-", appID))

	// If both namespaces already exist and wg0 is live inside wgNSPath, return current state cleanly.
	if fileExists(wgNSPath) && fileExists(appNSPath) {
		if stats, sErr := inspectInNetNS(wgNSPath, appID); sErr == nil && stats.PublicKey == wgPub {
			return AppNetwork{
				AppID:        appID,
				IPv6:         appIPv6,
				WGPublicKey:  wgPub,
				ListenPort:   stats.ListenPort,
				WGNetNSPath:  wgNSPath,
				AppNetNSPath: appNSPath,
			}, nil
		}
		// Partial/stale state; tear down and rebuild cleanly.
		_ = teardownNetNS(appNSPath)
		_ = teardownNetNS(wgNSPath)
	}

	if err := createPersistentNetNS(wgNSPath); err != nil {
		return AppNetwork{}, fmt.Errorf("create wg netns %s: %w", wgNSPath, err)
	}
	if err := createPersistentNetNS(appNSPath); err != nil {
		_ = teardownNetNS(wgNSPath)
		return AppNetwork{}, fmt.Errorf("create app netns %s: %w", appNSPath, err)
	}

	cleanupOnErr := func() {
		_ = teardownNetNS(appNSPath)
		_ = teardownNetNS(wgNSPath)
	}

	// 1. Create WireGuard link in HOST ROOT netns so its encrypted outer UDP socket
	// stays bound to the host's routing table (creating_net = host root netns),
	// then immediately move it into wg-<appID> before bringing it up.
	tmpWGName := ShortTempIfaceName("pwg", appID)
	if existing, err := netlink.LinkByName(tmpWGName); err == nil {
		_ = netlink.LinkDel(existing)
	}
	wgLink := &netlink.Wireguard{
		LinkAttrs: netlink.LinkAttrs{
			Name: tmpWGName,
			MTU:  DefaultAppMTU,
		},
	}
	if err := netlink.LinkAdd(wgLink); err != nil {
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("create wireguard link %s: %w", tmpWGName, err)
	}

	// Move wgLink into wg-<appID> netns.
	wgNSFile, err := os.Open(wgNSPath)
	if err != nil {
		_ = netlink.LinkDel(wgLink)
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("open wg netns %s: %w", wgNSPath, err)
	}
	if err := netlink.LinkSetNsFd(wgLink, int(wgNSFile.Fd())); err != nil {
		_ = wgNSFile.Close()
		_ = netlink.LinkDel(wgLink)
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("move %s into %s: %w", tmpWGName, wgNSPath, err)
	}
	_ = wgNSFile.Close()

	// 2. Create point-to-point veth pair inside wg-<appID>, move app end into app-<appID>.
	appNSFile, err := os.Open(appNSPath)
	if err != nil {
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("open app netns %s: %w", appNSPath, err)
	}
	defer appNSFile.Close()

	var vwgMAC, prtsMAC net.HardwareAddr
	var boundPort int

	err = runInNetNS(wgNSPath, func() error {
		// Rename tmpWGName -> wg0, configure private key + host-bound UDP listen port, and bring UP.
		l, err := netlink.LinkByName(tmpWGName)
		if err != nil {
			return fmt.Errorf("lookup moved wg link %s: %w", tmpWGName, err)
		}
		if err := netlink.LinkSetName(l, WGRouterIface); err != nil {
			return fmt.Errorf("rename %s -> %s: %w", tmpWGName, WGRouterIface, err)
		}
		l, err = netlink.LinkByName(WGRouterIface)
		if err != nil {
			return err
		}
		if err := netlink.LinkSetMTU(l, DefaultAppMTU); err != nil {
			return err
		}
		boundPort, err = configureWGAndBringUp(l, key.PrivateWG(), requestedPort, appID)
		if err != nil {
			return fmt.Errorf("configure/up %s: %w", WGRouterIface, err)
		}

		// Enable IPv6 forwarding strictly inside this private per-app WG router netns.
		for _, sc := range []struct{ p, v string }{
			{"/proc/sys/net/ipv6/conf/all/forwarding", "1"},
			{"/proc/sys/net/ipv6/conf/default/forwarding", "1"},
			{"/proc/sys/net/ipv6/conf/all/accept_ra", "0"},
			{"/proc/sys/net/ipv6/conf/default/accept_ra", "0"},
		} {
			_ = os.WriteFile(sc.p, []byte(sc.v), 0644)
		}

		if lo, err := netlink.LinkByName("lo"); err == nil {
			_ = netlink.LinkSetUp(lo)
		}

		// Create point-to-point veth pair (vwg0 <-> prts0) directly into app-<appID>.
		veth := &netlink.Veth{
			LinkAttrs: netlink.LinkAttrs{
				Name: WGRouterVethName,
				MTU:  DefaultAppMTU,
			},
			PeerName:      AppIfaceName,
			PeerNamespace: netlink.NsFd(int(appNSFile.Fd())),
		}
		if err := netlink.LinkAdd(veth); err != nil {
			return fmt.Errorf("create point-to-point veth %s/%s: %w", WGRouterVethName, AppIfaceName, err)
		}

		vwg, err := netlink.LinkByName(WGRouterVethName)
		if err != nil {
			return err
		}
		vwgMAC = append(net.HardwareAddr(nil), vwg.Attrs().HardwareAddr...)
		_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+WGRouterVethName+"/accept_dad", []byte("0"), 0644)
		_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+WGRouterVethName+"/dad_transmits", []byte("0"), 0644)
		if err := netlink.LinkSetUp(vwg); err != nil {
			return fmt.Errorf("set %s up: %w", WGRouterVethName, err)
		}

		// Assign deterministic link-local gateway address on vwg0 without DAD delay.
		gwIP := net.ParseIP(RouterLinkLocalIPv6)
		if err := netlink.AddrReplace(vwg, &netlink.Addr{
			IPNet: &net.IPNet{IP: gwIP, Mask: net.CIDRMask(64, 128)},
			Flags: unix.IFA_F_NODAD,
		}); err != nil {
			return fmt.Errorf("add link-local %s to %s: %w", RouterLinkLocalIPv6, WGRouterVethName, err)
		}

		// Route all outbound IPv6 traffic strictly out wg0.
		_, allIPv6, _ := net.ParseCIDR("::/0")
		if err := netlink.RouteReplace(&netlink.Route{
			LinkIndex: l.Attrs().Index,
			Dst:       allIPv6,
		}); err != nil {
			return fmt.Errorf("add ::/0 route on %s: %w", WGRouterIface, err)
		}

		// Route inbound traffic for appIPv6/128 to vwg0 (forwarded into app-<appID>).
		appNet := &net.IPNet{IP: net.IP(appIPv6.AsSlice()), Mask: net.CIDRMask(128, 128)}
		if err := netlink.RouteReplace(&netlink.Route{
			LinkIndex: vwg.Attrs().Index,
			Dst:       appNet,
		}); err != nil {
			return fmt.Errorf("add %s/128 route on %s: %w", appIPv6, WGRouterVethName, err)
		}
		return nil
	})
	if err != nil {
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("configure wg router netns: %w", err)
	}

	// 3. Configure prts0 inside app-<appID> (with permanent neighbor to vwg0 so gVisor netstack
	// gets zero-delay first-packet routing!).
	err = runInNetNS(appNSPath, func() error {
		if lo, err := netlink.LinkByName("lo"); err == nil {
			_ = netlink.LinkSetUp(lo)
		}
		prts, err := netlink.LinkByName(AppIfaceName)
		if err != nil {
			return fmt.Errorf("lookup %s in app netns: %w", AppIfaceName, err)
		}
		prtsMAC = append(net.HardwareAddr(nil), prts.Attrs().HardwareAddr...)
		if err := netlink.LinkSetMTU(prts, DefaultAppMTU); err != nil {
			return err
		}
		// Disable DAD so the derived IPv6 address is immediately usable (no tentative state delay).
		_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+AppIfaceName+"/accept_dad", []byte("0"), 0644)
		_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+AppIfaceName+"/dad_transmits", []byte("0"), 0644)
		_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+AppIfaceName+"/accept_ra", []byte("0"), 0644)
		// Allow unprivileged app runtimes (e.g. nobody wasmtime) to bind low ports inside their private netns.
		_ = os.WriteFile("/proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0644)
		if err := netlink.LinkSetUp(prts); err != nil {
			return fmt.Errorf("set %s up: %w", AppIfaceName, err)
		}

		appLinkLocal := net.ParseIP(AppLinkLocalIPv6)
		if err := netlink.AddrReplace(prts, &netlink.Addr{
			IPNet: &net.IPNet{IP: appLinkLocal, Mask: net.CIDRMask(64, 128)},
			Flags: unix.IFA_F_NODAD,
		}); err != nil {
			return fmt.Errorf("add link-local %s to %s: %w", AppLinkLocalIPv6, AppIfaceName, err)
		}

		if err := netlink.AddrReplace(prts, &netlink.Addr{
			IPNet: &net.IPNet{IP: net.IP(appIPv6.AsSlice()), Mask: net.CIDRMask(128, 128)},
			Flags: unix.IFA_F_NODAD,
		}); err != nil {
			return fmt.Errorf("add %s/128 to %s: %w", appIPv6, AppIfaceName, err)
		}

		gwIP := net.ParseIP(RouterLinkLocalIPv6)
		if err := netlink.NeighSet(&netlink.Neigh{
			LinkIndex:    prts.Attrs().Index,
			Family:       unix.AF_INET6,
			State:        netlink.NUD_PERMANENT,
			IP:           gwIP,
			HardwareAddr: vwgMAC,
		}); err != nil {
			return fmt.Errorf("set static neighbor for gateway %s: %w", RouterLinkLocalIPv6, err)
		}

		_, allIPv6, _ := net.ParseCIDR("::/0")
		if err := netlink.RouteReplace(&netlink.Route{
			LinkIndex: prts.Attrs().Index,
			Dst:       allIPv6,
			Gw:        gwIP,
		}); err != nil {
			return fmt.Errorf("add default IPv6 route via %s on %s: %w", RouterLinkLocalIPv6, AppIfaceName, err)
		}
		return nil
	})
	if err != nil {
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("configure app netns: %w", err)
	}

	// 4. Install permanent static neighbor for appIPv6 -> prtsMAC inside wg-<appID>.
	err = runInNetNS(wgNSPath, func() error {
		vwg, err := netlink.LinkByName(WGRouterVethName)
		if err != nil {
			return err
		}
		return netlink.NeighSet(&netlink.Neigh{
			LinkIndex:    vwg.Attrs().Index,
			Family:       unix.AF_INET6,
			State:        netlink.NUD_PERMANENT,
			IP:           net.IP(appIPv6.AsSlice()),
			HardwareAddr: prtsMAC,
		})
	})
	if err != nil {
		cleanupOnErr()
		return AppNetwork{}, fmt.Errorf("install permanent app neighbor in wg netns: %w", err)
	}

	return AppNetwork{
		AppID:        appID,
		IPv6:         appIPv6,
		WGPublicKey:  wgPub,
		ListenPort:   boundPort,
		WGNetNSPath:  wgNSPath,
		AppNetNSPath: appNSPath,
	}, nil
}

// ConfigurePeers atomically replaces the authorized WireGuard peers on appID's private wg0 router.
func (m *Manager) ConfigurePeers(appID string, peers []PeerSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	wgNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("wg-", appID))
	if !fileExists(wgNSPath) {
		return fmt.Errorf("app %q wireguard netns not found", appID)
	}

	wgPeers := make([]wgtypes.PeerConfig, 0, len(peers))
	for _, p := range peers {
		allowed := make([]net.IPNet, 0, len(p.AllowedIPs))
		for _, pfx := range p.AllowedIPs {
			bits := pfx.Bits()
			maskLen := 128
			if pfx.Addr().Is4() {
				maskLen = 32
			}
			allowed = append(allowed, net.IPNet{
				IP:   net.IP(pfx.Addr().AsSlice()),
				Mask: net.CIDRMask(bits, maskLen),
			})
		}
		pc := wgtypes.PeerConfig{
			PublicKey:         p.PublicKey,
			ReplaceAllowedIPs: true,
			AllowedIPs:        allowed,
		}
		if ep := strings.TrimSpace(p.Endpoint); ep != "" {
			udpAddr, err := net.ResolveUDPAddr("udp", ep)
			if err != nil {
				return fmt.Errorf("resolve peer endpoint %q: %w", ep, err)
			}
			pc.Endpoint = udpAddr
		}
		if p.Keepalive > 0 {
			ka := p.Keepalive
			pc.PersistentKeepaliveInterval = &ka
		}
		wgPeers = append(wgPeers, pc)
	}

	return runInNetNS(wgNSPath, func() error {
		cli, err := wgctrl.New()
		if err != nil {
			return fmt.Errorf("wgctrl.New: %w", err)
		}
		defer cli.Close()
		return cli.ConfigureDevice(WGRouterIface, wgtypes.Config{
			ReplacePeers: true,
			Peers:        wgPeers,
		})
	})
}

// InspectAppNetwork returns live WireGuard counters and peer state for appID.
func (m *Manager) InspectAppNetwork(appID string) (NetworkStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	wgNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("wg-", appID))
	return inspectInNetNS(wgNSPath, appID)
}

// TeardownAppNetwork unmounts and deletes both isolated namespaces for appID.
func (m *Manager) TeardownAppNetwork(appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	appNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("app-", appID))
	wgNSPath := filepath.Join(m.netNSRoot, SanitizeNSName("wg-", appID))
	err1 := teardownNetNS(appNSPath)
	err2 := teardownNetNS(wgNSPath)
	if err1 != nil {
		return err1
	}
	return err2
}

func configureWGAndBringUp(link netlink.Link, privKey wgtypes.Key, requestedPort int, appID string) (int, error) {
	cli, err := wgctrl.New()
	if err != nil {
		return 0, fmt.Errorf("wgctrl.New: %w", err)
	}
	defer cli.Close()

	ifaceName := link.Attrs().Name
	tryPorts := []int{}
	if requestedPort > 0 {
		tryPorts = append(tryPorts, requestedPort)
	} else {
		base := PreferredPort(appID)
		for i := 0; i < 32; i++ {
			tryPorts = append(tryPorts, PortRangeStart+((base-PortRangeStart+i)%PortRangeSpan))
		}
	}
	// Final fallback: kernel-chosen ephemeral port (0).
	tryPorts = append(tryPorts, 0)

	var lastErr error
	for _, port := range tryPorts {
		p := port
		cfg := wgtypes.Config{
			PrivateKey: &privKey,
			ListenPort: &p,
		}
		if err := cli.ConfigureDevice(ifaceName, cfg); err != nil {
			lastErr = err
			continue
		}
		if err := netlink.LinkSetUp(link); err != nil {
			lastErr = err
			_ = netlink.LinkSetDown(link)
			continue
		}
		dev, err := cli.Device(ifaceName)
		if err != nil {
			return 0, fmt.Errorf("read back wg device %s: %w", ifaceName, err)
		}
		return dev.ListenPort, nil
	}
	return 0, fmt.Errorf("failed to bind wireguard listen port: %w", lastErr)
}

func inspectInNetNS(wgNSPath string, appID string) (NetworkStats, error) {
	var stats NetworkStats
	err := runInNetNS(wgNSPath, func() error {
		cli, err := wgctrl.New()
		if err != nil {
			return err
		}
		defer cli.Close()
		dev, err := cli.Device(WGRouterIface)
		if err != nil {
			return err
		}
		stats = NetworkStats{
			AppID:      appID,
			ListenPort: dev.ListenPort,
			PublicKey:  dev.PublicKey,
			Peers:      make([]PeerStats, 0, len(dev.Peers)),
		}
		for _, p := range dev.Peers {
			allowed := make([]string, 0, len(p.AllowedIPs))
			for _, a := range p.AllowedIPs {
				allowed = append(allowed, a.String())
			}
			ep := ""
			if p.Endpoint != nil {
				ep = p.Endpoint.String()
			}
			stats.Peers = append(stats.Peers, PeerStats{
				PublicKey:     p.PublicKey,
				Endpoint:      ep,
				AllowedIPs:    allowed,
				LastHandshake: p.LastHandshakeTime,
				ReceiveBytes:  p.ReceiveBytes,
				TransmitBytes: p.TransmitBytes,
			})
		}
		return nil
	})
	return stats, err
}

func createPersistentNetNS(targetPath string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0700); err != nil {
		return err
	}
	if fileExists(targetPath) {
		_ = teardownNetNS(targetPath)
	}
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return err
	}
	_ = f.Close()

	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		// Never unlock a thread whose netns was mutated; let Go terminate the OS thread on return.
		if err := unix.Unshare(unix.CLONE_NEWNET); err != nil {
			errCh <- fmt.Errorf("unshare CLONE_NEWNET: %w", err)
			return
		}
		tid := unix.Gettid()
		src := fmt.Sprintf("/proc/self/task/%d/ns/net", tid)
		if err := unix.Mount(src, targetPath, "", unix.MS_BIND, ""); err != nil {
			errCh <- fmt.Errorf("bind mount %s -> %s: %w", src, targetPath, err)
			return
		}
		errCh <- nil
	}()
	if err := <-errCh; err != nil {
		_ = os.Remove(targetPath)
		return err
	}
	return nil
}

func runInNetNS(nsPath string, fn func() error) error {
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		// Intentionally do not unlock: Go destroys this OS thread when the goroutine exits,
		// guaranteeing the caller's threads stay in the root network namespace.
		fd, err := unix.Open(nsPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			errCh <- fmt.Errorf("open netns %s: %w", nsPath, err)
			return
		}
		if err := unix.Setns(fd, unix.CLONE_NEWNET); err != nil {
			_ = unix.Close(fd)
			errCh <- fmt.Errorf("setns %s: %w", nsPath, err)
			return
		}
		_ = unix.Close(fd)
		errCh <- fn()
	}()
	return <-errCh
}

func teardownNetNS(nsPath string) error {
	if !fileExists(nsPath) {
		return nil
	}
	_ = unix.Unmount(nsPath, unix.MNT_DETACH)
	if err := os.Remove(nsPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
