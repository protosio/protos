//go:build linux

package hostinit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	RunConfigDir = "/run/config"
	ProtosCfgDir = "/run/config/protos"
)

// IngestLocalMetadata attempts strictly typed metadata ingestion from local
// CD-ROM/ISO (NoCloud/Protos metadata) before base networking is configured.
func IngestLocalMetadata(logf func(string, ...any)) BootstrapMetadata {
	meta, ok := readCDROMMetadata(logf)
	if ok {
		applyBootstrapMetadata(meta, logf)
	}
	return meta
}

// IngestCloudMetadata queries cloud IMDS endpoints (Scaleway, Hetzner) once base
// networking is configured and writes normalized config files under /run/config/.
func IngestCloudMetadata(logf func(string, ...any)) BootstrapMetadata {
	meta, ok := readCloudIMDSMetadata(logf)
	if ok {
		applyBootstrapMetadata(meta, logf)
	}
	return meta
}

func applyBootstrapMetadata(meta BootstrapMetadata, logf func(string, ...any)) {
	if err := writeRunConfig(meta); err != nil {
		logf("warn: write /run/config: %v", err)
	}
	if meta.Hostname != "" {
		_ = unix.Sethostname([]byte(meta.Hostname))
	}
}

func readCDROMMetadata(logf func(string, ...any)) (BootstrapMetadata, bool) {
	candidates, _ := filepath.Glob("/dev/sr*")
	vds, _ := filepath.Glob("/dev/vd*")
	candidates = append(candidates, vds...)
	mnt := "/run/protos-meta-mnt"
	_ = os.MkdirAll(mnt, 0700)

	for _, dev := range candidates {
		// Skip partitions that look like OS/state partitions; metadata ISOs are whole-disk or small ISO9660 volumes.
		if err := unix.Mount(dev, mnt, "iso9660", unix.MS_RDONLY, ""); err != nil {
			continue
		}
		meta, ok := loadMetadataFromDir(mnt, logf)
		_ = unix.Unmount(mnt, 0)
		if ok {
			logf("ingested metadata from ISO9660 %s", dev)
			return meta, true
		}
	}
	return BootstrapMetadata{}, false
}

func loadMetadataFromDir(dir string, logf func(string, ...any)) (BootstrapMetadata, bool) {
	// 1. Existing LinuxKit-style metadata ISO layout: config.json with {"protos":{"entries":{...}}}
	if raw, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		if meta, ok := parseLegacyProtosJSON(raw); ok {
			return meta, true
		}
		if meta, err := ParseTypedUserData(raw); err == nil && (meta.InitOriginPublicKey != "" || meta.Network != nil) {
			return meta, true
		}
	}
	// 2. Direct Protos typed metadata files
	for _, name := range []string{"protos-meta.json", "protos-meta.yaml", "user-data"} {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			if meta, err := ParseTypedUserData(raw); err == nil && (meta.InitOriginPublicKey != "" || meta.Network != nil || meta.Hostname != "") {
				return meta, true
			} else if err != nil {
				logf("warn: rejected userdata in %s: %v", name, err)
			}
		}
	}
	// 3. Direct file layout: protos/init_origin_public_key
	if keyRaw, err := os.ReadFile(filepath.Join(dir, "protos", "init_origin_public_key")); err == nil {
		return BootstrapMetadata{InitOriginPublicKey: strings.TrimSpace(string(keyRaw))}, true
	}
	return BootstrapMetadata{}, false
}

// parseLegacyProtosJSON parses the JSON schema currently emitted by local_macos.go and scaleway.go
// ({"protos":{"entries":{"init_origin_public_key":{"content":"..."},"network":{"entries":{...}}}}}).
func parseLegacyProtosJSON(raw []byte) (BootstrapMetadata, bool) {
	var doc struct {
		Protos *struct {
			Entries map[string]struct {
				Content string `json:"content"`
				Entries map[string]struct {
					Content string `json:"content"`
				} `json:"entries"`
			} `json:"entries"`
		} `json:"protos"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Protos == nil {
		return BootstrapMetadata{}, false
	}
	var meta BootstrapMetadata
	if k, ok := doc.Protos.Entries["init_origin_public_key"]; ok {
		meta.InitOriginPublicKey = strings.TrimSpace(k.Content)
	}
	if netEntry, ok := doc.Protos.Entries["network"]; ok && len(netEntry.Entries) > 0 {
		nc := &StaticNetConfig{
			Interface: strings.TrimSpace(netEntry.Entries["interface"].Content),
			Address:   strings.TrimSpace(netEntry.Entries["address"].Content),
			Gateway:   strings.TrimSpace(netEntry.Entries["gateway"].Content),
			DNS:       strings.Fields(netEntry.Entries["dns"].Content),
		}
		if nc.Address != "" {
			meta.Network = nc
		}
	}
	return meta, meta.InitOriginPublicKey != "" || meta.Network != nil
}

func readCloudIMDSMetadata(logf func(string, ...any)) (BootstrapMetadata, bool) {
	vendor := readDMISysVendor()
	if strings.Contains(vendor, "scaleway") {
		if meta, ok := readScalewayIMDS(logf); ok {
			return meta, true
		}
		return readHetznerIMDS(logf)
	}
	if strings.Contains(vendor, "hetzner") {
		if meta, ok := readHetznerIMDS(logf); ok {
			return meta, true
		}
		return readScalewayIMDS(logf)
	}
	if meta, ok := readHetznerIMDS(logf); ok {
		return meta, true
	}
	return readScalewayIMDS(logf)
}

func readDMISysVendor() string {
	for _, p := range []string{"/sys/class/dmi/id/sys_vendor", "/sys/class/dmi/id/product_name"} {
		if b, err := os.ReadFile(p); err == nil {
			s := strings.ToLower(strings.TrimSpace(string(b)))
			if strings.Contains(s, "scaleway") || strings.Contains(s, "hetzner") {
				return s
			}
		}
	}
	return ""
}

func readHetznerIMDS(logf func(string, ...any)) (BootstrapMetadata, bool) {
	client := &http.Client{Timeout: 2 * time.Second}
	host, ok := fetchIMDSString(client, "http://169.254.169.254/hetzner/v1/metadata/hostname")
	if !ok {
		return BootstrapMetadata{}, false
	}
	meta := BootstrapMetadata{Hostname: host}
	if ip, ok := fetchIMDSString(client, "http://169.254.169.254/hetzner/v1/metadata/public-ipv4"); ok {
		meta.PublicIPv4 = ip
	}
	if id, ok := fetchIMDSString(client, "http://169.254.169.254/hetzner/v1/metadata/instance-id"); ok {
		meta.InstanceID = id
	}
	if ud, ok := fetchIMDSBytes(client, "http://169.254.169.254/hetzner/v1/userdata"); ok {
		if parsed, err := ParseTypedUserData(ud); err == nil {
			if parsed.InitOriginPublicKey != "" {
				meta.InitOriginPublicKey = parsed.InitOriginPublicKey
			}
			if parsed.Network != nil {
				meta.Network = parsed.Network
			}
		} else {
			logf("warn: ignoring invalid Hetzner userdata: %v", err)
		}
	}
	logf("ingested metadata from Hetzner IMDS (hostname=%s public_ipv4=%s has_init_key=%v)",
		meta.Hostname, meta.PublicIPv4, meta.InitOriginPublicKey != "")
	return meta, true
}

func readScalewayIMDS(logf func(string, ...any)) (BootstrapMetadata, bool) {
	endpoints := []struct {
		baseURL string
		localIP net.IP
	}{
		{baseURL: "http://169.254.42.42", localIP: net.IPv4zero},
		{baseURL: "http://[fd00:42::42]", localIP: net.IPv6zero},
	}

	client := &http.Client{Timeout: 2 * time.Second}
	for _, ep := range endpoints {
		confRaw, confOK := fetchIMDSBytes(client, ep.baseURL+"/conf?format=json")
		var meta BootstrapMetadata
		if confOK {
			meta.Hostname, meta.InstanceID, meta.PublicIPv4 = ParseScalewayConf(confRaw)
		}

		// Scaleway requires requests to /user_data/* to originate from a privileged TCP port (< 1024).
		ud, udOK := fetchPrivilegedIMDSBytes(ep.baseURL+"/user_data/cloud-init", ep.localIP)
		if !confOK && !udOK {
			continue
		}
		if udOK {
			if legacy, ok2 := parseLegacyProtosJSON(ud); ok2 {
				if legacy.InitOriginPublicKey != "" {
					meta.InitOriginPublicKey = legacy.InitOriginPublicKey
				}
				if legacy.Network != nil {
					meta.Network = legacy.Network
				}
			} else if parsed, err := ParseTypedUserData(ud); err == nil {
				if parsed.Hostname != "" && meta.Hostname == "" {
					meta.Hostname = parsed.Hostname
				}
				if parsed.InitOriginPublicKey != "" {
					meta.InitOriginPublicKey = parsed.InitOriginPublicKey
				}
				if parsed.Network != nil {
					meta.Network = parsed.Network
				}
			} else {
				logf("warn: ignoring invalid Scaleway userdata: %v", err)
			}
		}
		logf("ingested metadata from Scaleway IMDS (hostname=%s public_ipv4=%s has_init_key=%v)",
			meta.Hostname, meta.PublicIPv4, meta.InitOriginPublicKey != "")
		return meta, true
	}
	return BootstrapMetadata{}, false
}

// fetchPrivilegedIMDSBytes performs an HTTP GET originating from a privileged TCP
// source port (< 1024), as required by Scaleway's Instance Metadata user_data API.
func fetchPrivilegedIMDSBytes(rawURL string, localIP net.IP) ([]byte, bool) {
	if localIP == nil {
		localIP = net.IPv4zero
	}
	const maxPortAttempts = 16
	for attempt := 0; attempt < maxPortAttempts; attempt++ {
		port := 1023 - attempt
		dialer := &net.Dialer{
			Timeout:   2 * time.Second,
			LocalAddr: &net.TCPAddr{IP: localIP, Port: port},
		}
		transport := &http.Transport{
			DialContext:       dialer.DialContext,
			DisableKeepAlives: true,
		}
		client := &http.Client{
			Transport: transport,
			Timeout:   2 * time.Second,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			cancel()
			transport.CloseIdleConnections()
			return nil, false
		}
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			transport.CloseIdleConnections()
			if errors.Is(err, syscall.EADDRINUSE) {
				continue
			}
			return nil, false
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		resp.Body.Close()
		cancel()
		transport.CloseIdleConnections()
		if resp.StatusCode == http.StatusNotFound {
			return nil, false
		}
		if resp.StatusCode != http.StatusOK || readErr != nil || len(body) == 0 {
			return nil, false
		}
		return body, true
	}
	return nil, false
}

func fetchIMDSString(client *http.Client, url string) (string, bool) {
	raw, ok := fetchIMDSBytes(client, url)
	if !ok {
		return "", false
	}
	s := strings.TrimSpace(string(raw))
	return s, s != ""
}

func fetchIMDSBytes(client *http.Client, url string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil || len(body) == 0 {
		return nil, false
	}
	return body, true
}

func writeRunConfig(meta BootstrapMetadata) error {
	if err := os.MkdirAll(ProtosCfgDir, 0755); err != nil {
		return err
	}
	if meta.Hostname != "" {
		if err := os.WriteFile(filepath.Join(RunConfigDir, "hostname"), []byte(meta.Hostname+"\n"), 0644); err != nil {
			return err
		}
	}
	if meta.PublicIPv4 != "" {
		if err := os.WriteFile(filepath.Join(RunConfigDir, "public_ipv4"), []byte(meta.PublicIPv4+"\n"), 0644); err != nil {
			return err
		}
	}
	if meta.InstanceID != "" {
		if err := os.WriteFile(filepath.Join(RunConfigDir, "instance_id"), []byte(meta.InstanceID+"\n"), 0644); err != nil {
			return err
		}
	}
	if meta.InitOriginPublicKey != "" {
		if err := os.WriteFile(filepath.Join(ProtosCfgDir, "init_origin_public_key"), []byte(meta.InitOriginPublicKey+"\n"), 0600); err != nil {
			return err
		}
	}
	return nil
}
