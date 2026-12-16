package app

import (
	"context"
	"crypto/ed25519"
	"net"
	"net/netip"
	"testing"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/appnet"
	"github.com/protosio/protos/internal/catalog"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/pcrypto"
	appruntime "github.com/protosio/protos/internal/runtime"
	"github.com/protosio/protos/internal/tasks"
	"github.com/protosio/protos/internal/vault"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestCreateSealsKeyForBothCreatorAndTargetInstance(t *testing.T) {
	store := newTestAppDB(t)
	targetKey, err := pcrypto.CreateManager(store).GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	unrelatedKey, err := pcrypto.CreateManager(store).GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	targetInstanceID := insertTestMachineWithKey(t, store, "scaleway-vm", targetKey)

	manager := CreateManager("creator-peer", &fakeRuntimePlatform{}, store, tasks.NewManager(store))
	created, _, err := manager.CreateWithConfirmation(context.Background(), "docker.io/protosio/protos-e2e-probe:latest", "probe", targetInstanceID, false, 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	if created.EncryptedKeyEnvelope == "" {
		t.Fatal("expected non-empty EncryptedKeyEnvelope")
	}
	if got := vault.RecipientCount([]byte(created.EncryptedKeyEnvelope)); got != 2 {
		t.Fatalf("envelope recipient count = %d, want 2 (creator + target instance)", got)
	}

	// Target instance (distinct from creator) must unseal the exact app identity.
	var payload sealedAppKeyPayload
	if err := vault.UnsealJSON([]byte(created.EncryptedKeyEnvelope), targetKey, &payload); err != nil {
		t.Fatalf("target instance failed to unseal app key: %v", err)
	}
	if payload.PublicKey != created.PublicKey {
		t.Fatalf("unsealed public key = %q, want %q", payload.PublicKey, created.PublicKey)
	}
	if len(payload.Seed) != ed25519.SeedSize {
		t.Fatalf("unsealed seed len = %d, want %d", len(payload.Seed), ed25519.SeedSize)
	}
	priv := ed25519.NewKeyFromSeed(payload.Seed)
	reconstructed := &pcrypto.Key{Pub: priv.Public().(ed25519.PublicKey), Priv: priv}
	if reconstructed.PublicString() != created.PublicKey {
		t.Fatalf("reconstructed pubkey mismatch")
	}
	if reconstructed.IPv6Address().String() != created.IP.String() {
		t.Fatalf("reconstructed ipv6 = %s, want %s", reconstructed.IPv6Address(), created.IP)
	}

	// Unrelated peer must fail closed.
	var denied sealedAppKeyPayload
	if err := vault.UnsealJSON([]byte(created.EncryptedKeyEnvelope), unrelatedKey, &denied); err == nil {
		t.Fatal("expected unrelated key to be rejected by vault envelope")
	}
}

func TestComputeAppPeerSpecsEnforcesDefaultDenyAndDirectLocalPeering(t *testing.T) {
	store := newTestAppDB(t)
	km := pcrypto.CreateManager(store)

	hostKey, err := km.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	devAliceKey, _ := km.GenerateKey()
	devBobKey, _ := km.GenerateKey()
	appAKey, _ := km.GenerateKey()
	appLocalBKey, _ := km.GenerateKey()
	appRemoteCKey, _ := km.GenerateKey()
	appDeniedDKey, _ := km.GenerateKey()

	appA := App{ID: "app-a", Name: "alpha", PublicKey: appAKey.PublicString(), IP: net.ParseIP(appAKey.IPv6Address().String())}
	appLocalB := App{ID: "app-b", Name: "beta", PublicKey: appLocalBKey.PublicString(), IP: net.ParseIP(appLocalBKey.IPv6Address().String())}
	appRemoteC := App{ID: "app-c", Name: "gamma", PublicKey: appRemoteCKey.PublicString(), IP: net.ParseIP(appRemoteCKey.IPv6Address().String())}
	appDeniedD := App{ID: "app-d", Name: "delta", PublicKey: appDeniedDKey.PublicString(), IP: net.ParseIP(appDeniedDKey.IPv6Address().String())}

	policy := HostNetworkPolicy{
		HostWGPublicKey: hostKey.PublicWG(),
		HostIPv6:        hostKey.IPv6Address(),
		HostWGPort:      10999,
		Devices: []AuthorizedDevice{
			{ID: "dev-alice", UserID: "user-alice", Name: "alice-mac", PublicKey: devAliceKey.PublicString()},
			{ID: "dev-bob", UserID: "user-bob", Name: "bob-mac", PublicKey: devBobKey.PublicString()},
		},
	}

	localNets := map[string]appnet.AppNetwork{
		appLocalB.ID: {
			AppID:       appLocalB.ID,
			IPv6:        appLocalBKey.IPv6Address(),
			WGPublicKey: appLocalBKey.PublicWG(),
			ListenPort:  24111,
		},
	}

	grants := []catalog.AppGrant{
		// Grant local app B -> app A (should become direct loopback peer)
		{ID: "g1", AppID: appA.ID, SubjectKind: "app", SubjectID: appLocalB.ID, Capability: "read_api"},
		// Grant app A -> remote app C (directed grant on C; A still needs C in AllowedIPs for replies!)
		{ID: "g2", AppID: appRemoteC.ID, SubjectKind: "app", SubjectID: appA.Name, Capability: "read_api"},
		// Restrict user access on app A to Alice only
		{ID: "g3", AppID: appA.ID, SubjectKind: "user", SubjectID: "user-alice", Capability: "open"},
	}

	specs := ComputeAppPeerSpecs(appA, policy, []App{appA, appLocalB, appRemoteC, appDeniedD}, grants, localNets)
	if len(specs) != 2 {
		t.Fatalf("peer spec count = %d, want 2 (host relay + direct local peer B): %+v", len(specs), specs)
	}

	var hostPeer, directPeer *appnet.PeerSpec
	for i := range specs {
		switch specs[i].PublicKey {
		case hostKey.PublicWG():
			hostPeer = &specs[i]
		case appLocalBKey.PublicWG():
			directPeer = &specs[i]
		}
	}
	if hostPeer == nil {
		t.Fatal("missing host protosWG relay peer")
	}
	if hostPeer.Endpoint != "127.0.0.1:10999" {
		t.Fatalf("host peer endpoint = %q, want 127.0.0.1:10999", hostPeer.Endpoint)
	}

	allowed := map[string]bool{}
	for _, pfx := range hostPeer.AllowedIPs {
		allowed[pfx.String()] = true
	}
	for _, want := range []netip.Addr{hostKey.IPv6Address(), devAliceKey.IPv6Address(), appRemoteCKey.IPv6Address()} {
		if !allowed[netip.PrefixFrom(want, 128).String()] {
			t.Fatalf("host relay missing expected AllowedIP %s/128; got %v", want, hostPeer.AllowedIPs)
		}
	}
	for _, forbidden := range []netip.Addr{devBobKey.IPv6Address(), appDeniedDKey.IPv6Address(), appLocalBKey.IPv6Address(), appAKey.IPv6Address()} {
		if allowed[netip.PrefixFrom(forbidden, 128).String()] {
			t.Fatalf("host relay must NOT include %s/128; got %v", forbidden, hostPeer.AllowedIPs)
		}
	}

	if directPeer == nil {
		t.Fatal("missing direct loopback WireGuard peer for granted same-host app B")
	}
	if directPeer.Endpoint != "127.0.0.1:24111" {
		t.Fatalf("direct peer endpoint = %q, want 127.0.0.1:24111", directPeer.Endpoint)
	}
	if len(directPeer.AllowedIPs) != 1 || directPeer.AllowedIPs[0] != netip.PrefixFrom(appLocalBKey.IPv6Address(), 128) {
		t.Fatalf("direct peer AllowedIPs = %v, want [%s/128]", directPeer.AllowedIPs, appLocalBKey.IPv6Address())
	}
}

func TestReconcileOptionASandboxUnsealsKeyAndSyncsPeersLive(t *testing.T) {
	store := newTestAppDB(t)
	localKey, err := pcrypto.CreateManager(store).GetLocalKey()
	if err != nil {
		t.Fatal(err)
	}
	localPeerID, err := db.PeerIDFromPublicKeyString(localKey.PublicString())
	if err != nil {
		t.Fatal(err)
	}
	localInstanceID := insertTestMachineWithKey(t, store, "local-host", localKey)
	userDevKey, err := pcrypto.CreateManager(store).GenerateKey()
	if err != nil {
		t.Fatal(err)
	}

	rt := &fakeOptionAPlatform{imageExists: true}
	manager := CreateManager(localPeerID, rt, store, tasks.NewManager(store))
	manager.SetNetworkPolicyProvider(staticPolicyProvider{
		policy: HostNetworkPolicy{
			HostWGPublicKey: localKey.PublicWG(),
			HostIPv6:        localKey.IPv6Address(),
			HostWGPort:      10999,
			Devices: []AuthorizedDevice{
				{ID: "dev-1", UserID: "u-1", Name: "mac", PublicKey: userDevKey.PublicString()},
			},
		},
	})
	localNetChangedCalls := 0
	manager.SetOnLocalNetworkChanged(func() {
		localNetChangedCalls++
	})

	appA, _, err := manager.CreateWithConfirmation(context.Background(), "docker.io/protosio/protos-e2e-probe:latest", "app-a", localInstanceID, false, 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	appB, _, err := manager.CreateWithConfirmation(context.Background(), "docker.io/protosio/protos-e2e-probe:latest", "app-b", localInstanceID, false, 8080, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.StartWithConfirmation(context.Background(), appA.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.StartWithConfirmation(context.Background(), appB.Name); err != nil {
		t.Fatal(err)
	}

	manager.Notify()
	if err := manager.tasks.RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	sbA := rt.sandboxes[appA.ID]
	sbB := rt.sandboxes[appB.ID]
	if sbA == nil || sbB == nil {
		t.Fatalf("expected both sandboxes created, got A=%v B=%v", sbA, sbB)
	}
	if sbA.configuredKey == nil || sbA.configuredKey.PublicString() != appA.PublicKey {
		t.Fatalf("appA sandbox key mismatch: got %v want %s", sbA.configuredKey, appA.PublicKey)
	}
	if localNetChangedCalls == 0 {
		t.Fatal("expected onLocalNetworkChanged callback to fire after starting Option-A apps")
	}

	activeLocal := manager.ActiveLocalAppNetworks()
	if len(activeLocal) != 2 {
		t.Fatalf("ActiveLocalAppNetworks len = %d, want 2", len(activeLocal))
	}
	// Before grant, appA should ONLY have host relay peer (no direct peer to appB).
	if len(sbA.lastPeers) != 1 || sbA.lastPeers[0].PublicKey != localKey.PublicWG() {
		t.Fatalf("expected only host relay peer before app grant, got %+v", sbA.lastPeers)
	}

	// Grant appB -> appA and sync peers live (no restart!).
	if _, err := catalog.SetGrant(context.Background(), store, appA.ID, "", "app", appB.ID, "read_api", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SyncRunningAppPeers(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sbA.startCalls != 1 {
		t.Fatalf("SyncRunningAppPeers must not restart sandbox; startCalls = %d", sbA.startCalls)
	}
	if len(sbA.lastPeers) != 2 {
		t.Fatalf("expected direct peer added to appA after grant, got %+v", sbA.lastPeers)
	}
	if len(sbB.lastPeers) != 2 {
		t.Fatalf("expected reciprocal direct peer added to appB after grant, got %+v", sbB.lastPeers)
	}
}

func insertTestMachineWithKey(t *testing.T, store *db.DB, name string, key *pcrypto.Key) string {
	t.Helper()
	instanceID := db.MustNewUUIDv7()
	machineInsert := func() sq.InsertQuery {
		m := sq.New[db.MACHINE]("")
		return sq.InsertInto(m).ColumnValues(func(col *sq.Column) {
			col.SetString(m.ID, db.MustCanonicalUUID(instanceID))
			col.SetString(m.NAME, name)
			col.SetString(m.KIND, "cloud_vm")
			col.SetString(m.DESIRED_STATUS, "running")
			col.SetInt(m.REPLICATION_PRIORITY, 100)
		})
	}
	metadataInsert := func() sq.InsertQuery {
		cmm := sq.New[db.CLOUD_MACHINE_METADATA]("")
		return sq.InsertInto(cmm).ColumnValues(func(col *sq.Column) {
			col.SetString(cmm.ID, db.MustCanonicalUUID(instanceID))
			col.SetString(cmm.CLOUD_ID, "test-provider")
			col.SetString(cmm.PROVIDER_RESOURCE_ID, name)
			col.SetString(cmm.PUBLIC_IP, "127.0.0.1")
			col.SetString(cmm.LOCATION, "test")
			col.SetString(cmm.ARCHITECTURE, "amd64")
			col.SetString(cmm.PUBLIC_KEY, key.PublicString())
		})
	}
	if _, err := db.InsertWithReceiptContext(context.Background(), store, machineInsert, metadataInsert); err != nil {
		t.Fatalf("insert machine %s: %v", name, err)
	}
	return instanceID
}

type staticPolicyProvider struct {
	policy HostNetworkPolicy
}

func (s staticPolicyProvider) HostNetworkPolicy(context.Context) (HostNetworkPolicy, error) {
	return s.policy, nil
}

type fakeOptionAPlatform struct {
	imageExists bool
	sandboxes   map[string]*fakeOptionASandbox
	nextPort    int
}

func (f *fakeOptionAPlatform) Init() error { return nil }
func (f *fakeOptionAPlatform) GetSandbox(id string) (appruntime.RuntimeSandbox, error) {
	if sb, ok := f.sandboxes[id]; ok {
		return sb, nil
	}
	return nil, appruntime.ErrSandboxNotFound
}
func (f *fakeOptionAPlatform) GetAllSandboxes() (map[string]appruntime.RuntimeSandbox, error) {
	out := make(map[string]appruntime.RuntimeSandbox, len(f.sandboxes))
	for id, sb := range f.sandboxes {
		out[id] = sb
	}
	return out, nil
}
func (f *fakeOptionAPlatform) GetImage(string) (appruntime.PlatformImage, error) { return nil, nil }
func (f *fakeOptionAPlatform) ImageExistsLocally(string) (bool, error)           { return f.imageExists, nil }
func (f *fakeOptionAPlatform) GetAllImages() (map[string]appruntime.PlatformImage, error) {
	return nil, nil
}
func (f *fakeOptionAPlatform) PullImage(string) error   { f.imageExists = true; return nil }
func (f *fakeOptionAPlatform) RemoveImage(string) error { return nil }
func (f *fakeOptionAPlatform) NewSandbox(_ string, appID string, _ string, _ bool) (appruntime.RuntimeSandbox, error) {
	if f.sandboxes == nil {
		f.sandboxes = map[string]*fakeOptionASandbox{}
	}
	if f.nextPort == 0 {
		f.nextPort = 21000
	}
	f.nextPort++
	sb := &fakeOptionASandbox{id: appID, status: statusStopped, port: f.nextPort}
	f.sandboxes[appID] = sb
	return sb, nil
}
func (f *fakeOptionAPlatform) GetHWStats() (appruntime.HardwareStats, error) {
	return appruntime.HardwareStats{}, nil
}

type fakeOptionASandbox struct {
	id            string
	status        string
	port          int
	startCalls    int
	configuredKey *pcrypto.Key
	lastPeers     []appnet.PeerSpec
	netCfg        appnet.AppNetwork
}

var _ appruntime.OptionANetworkedSandbox = (*fakeOptionASandbox)(nil)

func (s *fakeOptionASandbox) ConfigureNetwork(key *pcrypto.Key, peers []appnet.PeerSpec) (appnet.AppNetwork, error) {
	s.configuredKey = key
	s.lastPeers = append([]appnet.PeerSpec(nil), peers...)
	s.netCfg = appnet.AppNetwork{
		AppID:       s.id,
		IPv6:        key.IPv6Address(),
		WGPublicKey: key.PublicWG(),
		ListenPort:  s.port,
	}
	return s.netCfg, nil
}

func (s *fakeOptionASandbox) UpdatePeers(peers []appnet.PeerSpec) error {
	s.lastPeers = append([]appnet.PeerSpec(nil), peers...)
	return nil
}

func (s *fakeOptionASandbox) Network() appnet.AppNetwork { return s.netCfg }
func (s *fakeOptionASandbox) Start(net.IP) error         { s.startCalls++; s.status = statusRunning; return nil }
func (s *fakeOptionASandbox) Stop() error                { s.status = statusStopped; return nil }
func (s *fakeOptionASandbox) Update() error              { return nil }
func (s *fakeOptionASandbox) Remove() error              { return nil }
func (s *fakeOptionASandbox) GetID() string              { return s.id }
func (s *fakeOptionASandbox) GetStatus() string          { return s.status }
func (s *fakeOptionASandbox) GetLogs() ([]byte, error)   { return nil, nil }
func (s *fakeOptionASandbox) GetExitCode() int           { return 0 }

var _ wgtypes.Key
