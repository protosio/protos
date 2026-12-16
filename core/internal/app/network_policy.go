package app

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/protosio/protos/internal/appnet"
	"github.com/protosio/protos/internal/catalog"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/pcrypto"
	appruntime "github.com/protosio/protos/internal/runtime"
	"github.com/protosio/protos/internal/vault"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const defaultHostWireGuardPort = 10999

// AuthorizedDevice describes an active user device allowed to join the Protos mesh.
type AuthorizedDevice struct {
	ID        string
	UserID    string
	Name      string
	PublicKey string
}

// AuthorizedInstance describes an active cluster machine in the Protos mesh.
type AuthorizedInstance struct {
	ID        string
	Name      string
	PublicKey string
}

// HostNetworkPolicy provides the local host's WireGuard identity and active mesh
// membership needed to compute least-privilege Option-A per-app WireGuard peers.
type HostNetworkPolicy struct {
	HostWGPublicKey wgtypes.Key
	HostIPv6        netip.Addr
	HostWGPort      int
	Devices         []AuthorizedDevice
	Instances       []AuthorizedInstance
}

// NetworkPolicyProvider supplies live host WireGuard & mesh membership state to app.Manager.
type NetworkPolicyProvider interface {
	HostNetworkPolicy(ctx context.Context) (HostNetworkPolicy, error)
}

// LocalAppNetwork describes one currently running local Option-A app router that
// host protosWG should peer with over loopback UDP.
type LocalAppNetwork struct {
	AppID       string
	Name        string
	WGPublicKey string
	IPv6        netip.Addr
	ListenPort  int
}

type sealedAppKeyPayload struct {
	PublicKey string `json:"public_key"`
	Seed      []byte `json:"seed"`
}

// SetNetworkPolicyProvider configures how app.Manager resolves Option-A WireGuard peer policies.
func (am *Manager) SetNetworkPolicyProvider(provider NetworkPolicyProvider) {
	if am == nil {
		return
	}
	am.policyMu.Lock()
	am.networkPolicy = provider
	am.policyMu.Unlock()
}

// SetOnLocalNetworkChanged registers a callback invoked whenever local Option-A app
// networks start, stop, or are removed so host protosWG reconciles local app peers promptly.
func (am *Manager) SetOnLocalNetworkChanged(fn func()) {
	if am == nil {
		return
	}
	am.policyMu.Lock()
	am.onLocalNetChanged = fn
	am.policyMu.Unlock()
}

func (am *Manager) notifyLocalNetworkChanged() {
	if am == nil {
		return
	}
	am.policyMu.Lock()
	fn := am.onLocalNetChanged
	am.policyMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (am *Manager) getNetworkPolicyProvider() NetworkPolicyProvider {
	if am == nil {
		return nil
	}
	am.policyMu.Lock()
	defer am.policyMu.Unlock()
	return am.networkPolicy
}

// unsealAppKey decrypts application.EncryptedKeyEnvelope with the local node's
// private key and verifies the reconstructed Ed25519 key matches application.PublicKey
// and its derived IPv6 overlay address.
func (am *Manager) unsealAppKey(application App) (*pcrypto.Key, error) {
	if am == nil || am.db == nil {
		return nil, fmt.Errorf("cannot unseal app key without database")
	}
	envelope := strings.TrimSpace(application.EncryptedKeyEnvelope)
	if envelope == "" {
		return nil, fmt.Errorf("app '%s'[%s] is missing encrypted_key_envelope", application.Name, application.ID)
	}
	localKey, err := pcrypto.CreateManager(am.db).GetLocalKey()
	if err != nil || localKey == nil {
		return nil, fmt.Errorf("load local node key to unseal app '%s': %w", application.Name, err)
	}

	var payload sealedAppKeyPayload
	if err := vault.UnsealJSON([]byte(envelope), localKey, &payload); err != nil {
		return nil, fmt.Errorf("unseal key envelope for app '%s'[%s]: %w", application.Name, application.ID, err)
	}
	if len(payload.Seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("unsealed key seed for app '%s'[%s] has invalid length %d", application.Name, application.ID, len(payload.Seed))
	}

	priv := ed25519.NewKeyFromSeed(payload.Seed)
	pub := priv.Public().(ed25519.PublicKey)
	key := &pcrypto.Key{Pub: pub, Priv: priv}

	if expectedPub := strings.TrimSpace(application.PublicKey); expectedPub != "" && key.PublicString() != expectedPub {
		return nil, fmt.Errorf("unsealed key mismatch for app '%s'[%s]: envelope key does not match declared public_key", application.Name, application.ID)
	}
	if strings.TrimSpace(payload.PublicKey) != "" && payload.PublicKey != key.PublicString() {
		return nil, fmt.Errorf("unsealed key payload mismatch for app '%s'[%s]", application.Name, application.ID)
	}
	if application.IP != nil {
		derivedIP := key.IPv6Address()
		if !derivedIP.IsValid() || derivedIP.String() != application.IP.String() {
			return nil, fmt.Errorf("unsealed key IPv6 %s does not match declared app IP %s", derivedIP.String(), application.IP.String())
		}
	}
	return key, nil
}

// ActiveLocalAppNetworks returns the live Option-A WireGuard network metadata for
// every currently running local sandbox on this host.
func (am *Manager) ActiveLocalAppNetworks() []LocalAppNetwork {
	if am == nil || am.runtime == nil {
		return nil
	}
	sandboxes, err := am.runtime.GetAllSandboxes()
	if err != nil {
		log.Debugf("failed to inspect sandboxes for active local app networks: %v", err)
		return nil
	}
	namesByID := map[string]string{}
	if am.db != nil && am.db.Initialized() {
		if apps, err := am.GetAll(); err == nil {
			for _, application := range apps {
				namesByID[application.ID] = application.Name
			}
		}
	}
	out := make([]LocalAppNetwork, 0, len(sandboxes))
	for id, sb := range sandboxes {
		if sb.GetStatus() != statusRunning {
			continue
		}
		nsb, ok := sb.(appruntime.OptionANetworkedSandbox)
		if !ok {
			continue
		}
		netCfg := nsb.Network()
		if !netCfg.IPv6.IsValid() || netCfg.ListenPort <= 0 || netCfg.WGPublicKey == (wgtypes.Key{}) {
			continue
		}
		out = append(out, LocalAppNetwork{
			AppID:       id,
			Name:        namesByID[id],
			WGPublicKey: netCfg.WGPublicKey.String(),
			IPv6:        netCfg.IPv6,
			ListenPort:  netCfg.ListenPort,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].AppID < out[j].AppID
	})
	return out
}

// SyncRunningAppPeers refreshes the WireGuard peer allowlists on all currently
// running local Option-A app routers without restarting any workload.
func (am *Manager) SyncRunningAppPeers(ctx context.Context) error {
	if am == nil || am.runtime == nil || am.db == nil || !am.db.Initialized() {
		return nil
	}
	provider := am.getNetworkPolicyProvider()
	if provider == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	policy, err := provider.HostNetworkPolicy(ctx)
	if err != nil {
		return fmt.Errorf("resolve host network policy: %w", err)
	}
	allApps, err := am.GetAll()
	if err != nil {
		return fmt.Errorf("list apps for peer sync: %w", err)
	}
	grants, err := catalog.ListGrants(ctx, am.db, "")
	if err != nil {
		return fmt.Errorf("list app grants for peer sync: %w", err)
	}
	sandboxes, err := am.runtime.GetAllSandboxes()
	if err != nil {
		return fmt.Errorf("list sandboxes for peer sync: %w", err)
	}

	localNets := collectActiveOptionANetworks(sandboxes)
	appsByID := make(map[string]App, len(allApps))
	for _, application := range allApps {
		appsByID[application.ID] = application
	}

	var firstErr error
	for id, sb := range sandboxes {
		if sb.GetStatus() != statusRunning {
			continue
		}
		nsb, ok := sb.(appruntime.OptionANetworkedSandbox)
		if !ok {
			continue
		}
		application, found := appsByID[id]
		if !found || !am.shouldReconcile(application) {
			continue
		}
		peers := ComputeAppPeerSpecs(application, policy, allApps, grants, localNets)
		if err := nsb.UpdatePeers(peers); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("update Option-A peers for app '%s'[%s]: %w", application.Name, application.ID, err)
		}
	}
	return firstErr
}

func (am *Manager) resolvePeersForApp(ctx context.Context, target App) ([]appnet.PeerSpec, error) {
	provider := am.getNetworkPolicyProvider()
	if provider == nil {
		return []appnet.PeerSpec{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	policy, err := provider.HostNetworkPolicy(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve host network policy for app '%s': %w", target.Name, err)
	}
	allApps, err := am.GetAll()
	if err != nil {
		return nil, fmt.Errorf("list apps for peer resolution: %w", err)
	}
	grants, err := catalog.ListGrants(ctx, am.db, "")
	if err != nil {
		return nil, fmt.Errorf("list app grants for peer resolution: %w", err)
	}
	var localNets map[string]appnet.AppNetwork
	if am.runtime != nil {
		if sandboxes, sErr := am.runtime.GetAllSandboxes(); sErr == nil {
			localNets = collectActiveOptionANetworks(sandboxes)
		}
	}
	return ComputeAppPeerSpecs(target, policy, allApps, grants, localNets), nil
}

func collectActiveOptionANetworks(sandboxes map[string]appruntime.RuntimeSandbox) map[string]appnet.AppNetwork {
	out := make(map[string]appnet.AppNetwork, len(sandboxes))
	for id, sb := range sandboxes {
		if sb.GetStatus() != statusRunning {
			continue
		}
		nsb, ok := sb.(appruntime.OptionANetworkedSandbox)
		if !ok {
			continue
		}
		netCfg := nsb.Network()
		if !netCfg.IPv6.IsValid() || netCfg.ListenPort <= 0 || netCfg.WGPublicKey == (wgtypes.Key{}) {
			continue
		}
		out[id] = netCfg
	}
	return out
}

// ComputeAppPeerSpecs derives the strict least-privilege WireGuard PeerSpec list
// for target's private wg-<app> router:
//   - Host protosWG relay peer (127.0.0.1:<HostWGPort>) carrying strictly enumerated
//     /128 AllowedIPs: host IPv6 (DNS/management), authorized org user devices,
//     explicitly granted instances, and explicitly granted remote apps.
//   - Direct loopback WireGuard peers (127.0.0.1:<peerListenPort>) for explicitly
//     granted running apps hosted on this same machine.
//
// Inter-app traffic is strictly default-deny: two apps may communicate only when
// an explicit app_grants record authorizes subject_kind="app" between them.
func ComputeAppPeerSpecs(
	target App,
	policy HostNetworkPolicy,
	allApps []App,
	grants []catalog.AppGrant,
	localNetworks map[string]appnet.AppNetwork,
) []appnet.PeerSpec {
	hostRelayAllowed := map[netip.Addr]struct{}{}
	addHostAllowed := func(addr netip.Addr) {
		if addr.IsValid() && addr.Is6() {
			hostRelayAllowed[addr] = struct{}{}
		}
	}

	if policy.HostIPv6.IsValid() {
		addHostAllowed(policy.HostIPv6)
	}

	// 1. User / device authorization: if explicit user/device grants exist for this
	// app, restrict strictly to those subjects; otherwise allow active org user devices.
	explicitUserGrants := make([]catalog.AppGrant, 0)
	explicitInstanceGrants := make([]catalog.AppGrant, 0)
	for _, g := range grants {
		if !strings.EqualFold(strings.TrimSpace(g.AppID), strings.TrimSpace(target.ID)) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(g.SubjectKind)) {
		case "user", "device":
			explicitUserGrants = append(explicitUserGrants, g)
		case "instance", "machine":
			explicitInstanceGrants = append(explicitInstanceGrants, g)
		}
	}

	for _, dev := range policy.Devices {
		if len(explicitUserGrants) > 0 && !deviceMatchesGrants(dev, explicitUserGrants) {
			continue
		}
		if addr, ok := ipv6FromPublicKey(dev.PublicKey); ok {
			addHostAllowed(addr)
		}
	}

	for _, inst := range policy.Instances {
		if len(explicitInstanceGrants) == 0 || !instanceMatchesGrants(inst, explicitInstanceGrants) {
			continue
		}
		if addr, ok := ipv6FromPublicKey(inst.PublicKey); ok {
			addHostAllowed(addr)
		}
	}

	// 2. Inter-app authorization: strictly default-deny unless an explicit app_grants
	// record authorizes communication between target and peerApp.
	directPeers := make([]appnet.PeerSpec, 0)
	seenDirectKeys := map[wgtypes.Key]struct{}{}
	for _, peerApp := range allApps {
		if strings.EqualFold(peerApp.ID, target.ID) {
			continue
		}
		if !appsHaveMutualOrDirectedGrant(target, peerApp, grants) {
			continue
		}
		if localNet, ok := localNetworks[peerApp.ID]; ok && localNet.IPv6.IsValid() && localNet.ListenPort > 0 && localNet.WGPublicKey != (wgtypes.Key{}) {
			if _, dup := seenDirectKeys[localNet.WGPublicKey]; !dup {
				seenDirectKeys[localNet.WGPublicKey] = struct{}{}
				directPeers = append(directPeers, appnet.PeerSpec{
					PublicKey:  localNet.WGPublicKey,
					Endpoint:   fmt.Sprintf("127.0.0.1:%d", localNet.ListenPort),
					AllowedIPs: []netip.Prefix{netip.PrefixFrom(localNet.IPv6, 128)},
				})
			}
			continue
		}
		if peerAddr, ok := ipv6FromApp(peerApp); ok {
			addHostAllowed(peerAddr)
		}
	}

	// Never add target's own IP as a remote AllowedIP.
	if selfAddr, ok := ipv6FromApp(target); ok {
		delete(hostRelayAllowed, selfAddr)
	}

	peers := make([]appnet.PeerSpec, 0, 1+len(directPeers))
	if policy.HostWGPublicKey != (wgtypes.Key{}) && len(hostRelayAllowed) > 0 {
		hostPort := policy.HostWGPort
		if hostPort <= 0 {
			hostPort = defaultHostWireGuardPort
		}
		prefixes := make([]netip.Prefix, 0, len(hostRelayAllowed))
		for addr := range hostRelayAllowed {
			prefixes = append(prefixes, netip.PrefixFrom(addr, 128))
		}
		sort.Slice(prefixes, func(i, j int) bool {
			return prefixes[i].Addr().Compare(prefixes[j].Addr()) < 0
		})
		peers = append(peers, appnet.PeerSpec{
			PublicKey:  policy.HostWGPublicKey,
			Endpoint:   fmt.Sprintf("127.0.0.1:%d", hostPort),
			AllowedIPs: prefixes,
		})
	}

	sort.Slice(directPeers, func(i, j int) bool {
		return directPeers[i].PublicKey.String() < directPeers[j].PublicKey.String()
	})
	peers = append(peers, directPeers...)
	return peers
}

func deviceMatchesGrants(dev AuthorizedDevice, grants []catalog.AppGrant) bool {
	for _, g := range grants {
		subj := strings.TrimSpace(g.SubjectID)
		switch strings.ToLower(strings.TrimSpace(g.SubjectKind)) {
		case "user":
			if strings.EqualFold(dev.UserID, subj) {
				return true
			}
		case "device":
			if strings.EqualFold(dev.ID, subj) || strings.EqualFold(dev.Name, subj) {
				return true
			}
		}
	}
	return false
}

func instanceMatchesGrants(inst AuthorizedInstance, grants []catalog.AppGrant) bool {
	for _, g := range grants {
		subj := strings.TrimSpace(g.SubjectID)
		if strings.EqualFold(inst.ID, subj) || strings.EqualFold(inst.Name, subj) {
			return true
		}
	}
	return false
}

func appsHaveMutualOrDirectedGrant(a App, b App, grants []catalog.AppGrant) bool {
	for _, g := range grants {
		if !strings.EqualFold(strings.TrimSpace(g.SubjectKind), "app") {
			continue
		}
		if strings.EqualFold(g.AppID, a.ID) && matchesAppRef(g.SubjectID, b) {
			return true
		}
		if strings.EqualFold(g.AppID, b.ID) && matchesAppRef(g.SubjectID, a) {
			return true
		}
	}
	return false
}

func matchesAppRef(ref string, candidate App) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	return strings.EqualFold(ref, candidate.ID) || strings.EqualFold(ref, candidate.Name)
}

func ipv6FromPublicKey(publicKey string) (netip.Addr, bool) {
	key, err := pcrypto.CreatePublicKeyFromBase64(strings.TrimSpace(publicKey))
	if err != nil || len(key.Pub) != ed25519.PublicKeySize {
		return netip.Addr{}, false
	}
	addr := key.IPv6Address()
	return addr, addr.IsValid() && addr.Is6()
}

func ipv6FromApp(application App) (netip.Addr, bool) {
	if application.IP != nil {
		if addr, ok := netip.AddrFromSlice(application.IP.To16()); ok && addr.Is6() {
			return addr, true
		}
	}
	return ipv6FromPublicKey(application.PublicKey)
}

func (am *Manager) lookupTargetInstancePublicKey(ctx context.Context, instanceRef string) string {
	instanceRef = strings.TrimSpace(instanceRef)
	if instanceRef == "" || am == nil || am.db == nil {
		return ""
	}
	if _, err := db.CanonicalUUID(instanceRef); err == nil {
		if pub, qErr := db.SelectOneContext(ctx, am.db, createAppInstancePublicKeyQueryMapper(instanceRef)); qErr == nil {
			return strings.TrimSpace(pub)
		}
	}
	if pub, qErr := db.SelectOneContext(ctx, am.db, createAppInstancePublicKeyByNameQueryMapper(instanceRef)); qErr == nil {
		return strings.TrimSpace(pub)
	}
	return ""
}
