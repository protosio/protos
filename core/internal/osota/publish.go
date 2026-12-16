package osota

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultReleasePubKeyPath = "/os/certs/os-release.pub"
	EnvReleasePubKey         = "PROTOS_OS_RELEASE_PUBKEY"
	EnvReleasePubKeyFile     = "PROTOS_OS_RELEASE_PUBKEY_FILE"
)

// BuildMeta matches the JSON metadata artifact emitted by os/scripts/build-os.sh
// alongside every slot image and signed UKI.
type BuildMeta struct {
	Version             string `json:"version"`
	Arch                string `json:"arch"`
	Slot                string `json:"slot"`
	Profile             string `json:"profile"`
	KernelVersion       string `json:"kernel_version"`
	SlotImage           string `json:"slot_image"`
	UKIName             string `json:"uki_name"`
	VerityRootHash      string `json:"verity_root_hash"`
	VeritySalt          string `json:"verity_salt"`
	VerityDataBlocks    uint64 `json:"verity_data_blocks"`
	VerityDataBlockSize uint32 `json:"verity_data_block_size"`
	VerityHashBlockSize uint32 `json:"verity_hash_block_size"`
}

// PublishFromMeta signs and FastCDC/BLAKE3-indexes a built Protos Linux Server
// slot image + UKI described by metaPath directly into this Provider's Store so
// the running node immediately serves it over /protos/os-ota/0.0.1.
func (p *Provider) PublishFromMeta(metaPath, privKeyPath string, copyChunks bool) (SignedRelease, string, error) {
	if p == nil || p.store == nil {
		return SignedRelease{}, "", fmt.Errorf("osota provider is not initialized")
	}
	rawMeta, err := os.ReadFile(strings.TrimSpace(metaPath))
	if err != nil {
		return SignedRelease{}, "", fmt.Errorf("read build meta %s: %w", metaPath, err)
	}
	var m BuildMeta
	if err := json.Unmarshal(rawMeta, &m); err != nil {
		return SignedRelease{}, "", fmt.Errorf("parse build meta %s: %w", metaPath, err)
	}
	metaDir := filepath.Dir(strings.TrimSpace(metaPath))
	slotPath := filepath.Join(metaDir, m.SlotImage)
	ukiPath := filepath.Join(metaDir, m.UKIName)

	priv, err := LoadSigningKey(privKeyPath)
	if err != nil {
		return SignedRelease{}, "", err
	}
	pub := priv.Public().(ed25519.PublicKey)

	var slotEntries, ukiEntries []ChunkEntry
	var slotIdxH, slotFullH, ukiIdxH, ukiFullH [32]byte
	var slotBytes, ukiBytes uint64

	if copyChunks {
		slotEntries, slotIdxH, slotFullH, slotBytes, err = p.store.IngestFile(slotPath)
		if err != nil {
			return SignedRelease{}, "", fmt.Errorf("ingest slot image %s: %w", slotPath, err)
		}
		ukiEntries, ukiIdxH, ukiFullH, ukiBytes, err = p.store.IngestFile(ukiPath)
		if err != nil {
			return SignedRelease{}, "", fmt.Errorf("ingest UKI %s: %w", ukiPath, err)
		}
	} else {
		slotEntries, slotIdxH, slotFullH, slotBytes, err = p.IndexBackingFile(slotPath)
		if err != nil {
			return SignedRelease{}, "", fmt.Errorf("index slot image %s: %w", slotPath, err)
		}
		ukiEntries, ukiIdxH, ukiFullH, ukiBytes, err = p.IndexBackingFile(ukiPath)
		if err != nil {
			return SignedRelease{}, "", fmt.Errorf("index UKI %s: %w", ukiPath, err)
		}
	}

	mf := ReleaseManifest{
		SchemaVersion:      ReleaseSchemaVersion,
		Version:            m.Version,
		Arch:               m.Arch,
		Profile:            m.Profile,
		KernelVersion:      m.KernelVersion,
		BuiltAt:            time.Now().UTC().Format(time.RFC3339),
		SlotTotalBytes:     slotBytes,
		SlotBLAKE3:         hex.EncodeToString(slotFullH[:]),
		SlotChunkCount:     uint32(len(slotEntries)),
		SlotChunkIndexHash: hex.EncodeToString(slotIdxH[:]),
		UKITotalBytes:      ukiBytes,
		UKIBLAKE3:          hex.EncodeToString(ukiFullH[:]),
		UKIChunkCount:      uint32(len(ukiEntries)),
		UKIChunkIndexHash:  hex.EncodeToString(ukiIdxH[:]),
		VerityRootHash:     m.VerityRootHash,
		VeritySalt:         m.VeritySalt,
		VerityDataBlocks:   m.VerityDataBlocks,
		VerityDataBlkSize:  m.VerityDataBlockSize,
		VerityHashBlkSize:  m.VerityHashBlockSize,
		SwarmFSScope:       "public/protos-os",
	}
	sr, err := SignRelease(mf, priv)
	if err != nil {
		return SignedRelease{}, "", err
	}
	if err := p.store.PutRelease(sr); err != nil {
		return SignedRelease{}, "", err
	}
	return sr, base64.StdEncoding.EncodeToString(pub), nil
}

// LoadSigningKey loads an Ed25519 signing private key from privKeyPath,
// accepting either a base64-encoded 32-byte seed (emitted by protos-os-release
// keygen), a base64-encoded 64-byte private key, or a PKCS#8 PEM block.
func LoadSigningKey(privKeyPath string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(strings.TrimSpace(privKeyPath))
	if err != nil {
		return nil, fmt.Errorf("read OS release signing key %s: %w", privKeyPath, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "-----BEGIN ") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, fmt.Errorf("invalid PEM private key in %s", privKeyPath)
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS8 private key in %s: %w", privKeyPath, err)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("key in %s is %T, want ed25519.PrivateKey", privKeyPath, parsed)
		}
		return priv, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("decode base64 signing key in %s: %w", privKeyPath, err)
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, fmt.Errorf("invalid Ed25519 private key length %d in %s", len(decoded), privKeyPath)
	}
}

// LoadDefaultTrustedKeys loads pinned Ed25519 OS release public keys from
// PROTOS_OS_RELEASE_PUBKEY, PROTOS_OS_RELEASE_PUBKEY_FILE, and /os/certs/os-release.pub.
// Fails closed if no valid trusted key is configured.
func LoadDefaultTrustedKeys() ([]ed25519.PublicKey, error) {
	paths := make([]string, 0, 2)
	if p := strings.TrimSpace(os.Getenv(EnvReleasePubKeyFile)); p != "" {
		paths = append(paths, p)
	}
	paths = append(paths, DefaultReleasePubKeyPath)
	return LoadTrustedKeys(paths, os.Getenv(EnvReleasePubKey))
}

// LoadTrustedKeys parses and deduplicates Ed25519 public keys from the given
// files (ignoring missing files) and optional inline envValue.
func LoadTrustedKeys(paths []string, envValue string) ([]ed25519.PublicKey, error) {
	var all []ed25519.PublicKey
	if strings.TrimSpace(envValue) != "" {
		parsed, err := ParseTrustedKeys([]byte(envValue))
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", EnvReleasePubKey, err)
		}
		all = append(all, parsed...)
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read trusted OS release key file %s: %w", p, err)
		}
		parsed, err := ParseTrustedKeys(raw)
		if err != nil {
			return nil, fmt.Errorf("parse trusted OS release key file %s: %w", p, err)
		}
		all = append(all, parsed...)
	}
	deduped := dedupeEd25519Keys(all)
	if len(deduped) == 0 {
		return nil, fmt.Errorf("no trusted OS release public keys configured (expected %s or %s)", DefaultReleasePubKeyPath, EnvReleasePubKey)
	}
	return deduped, nil
}

// ParseTrustedKeys parses one or more Ed25519 public keys encoded as PKIX PEM
// blocks or newline/comma-separated base64 32-byte raw keys.
func ParseTrustedKeys(raw []byte) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}

	if strings.Contains(trimmed, "-----BEGIN ") {
		rest := []byte(trimmed)
		for len(rest) > 0 {
			block, next := pem.Decode(rest)
			if block == nil {
				break
			}
			rest = next
			parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse PKIX PEM public key: %w", err)
			}
			pub, ok := parsed.(ed25519.PublicKey)
			if !ok {
				return nil, fmt.Errorf("PEM key is %T, want ed25519.PublicKey", parsed)
			}
			keys = append(keys, pub)
		}
		if len(keys) == 0 {
			return nil, fmt.Errorf("no valid PEM public keys found")
		}
		return dedupeEd25519Keys(keys), nil
	}

	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, tok := range strings.Split(line, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			decoded, err := base64.StdEncoding.DecodeString(tok)
			if err != nil || len(decoded) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("invalid base64 Ed25519 public key %q", tok)
			}
			keys = append(keys, ed25519.PublicKey(decoded))
		}
	}
	return dedupeEd25519Keys(keys), nil
}

func dedupeEd25519Keys(keys []ed25519.PublicKey) []ed25519.PublicKey {
	seen := make(map[string]struct{}, len(keys))
	out := make([]ed25519.PublicKey, 0, len(keys))
	for _, k := range keys {
		if len(k) != ed25519.PublicKeySize {
			continue
		}
		s := base64.StdEncoding.EncodeToString(k)
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, k)
	}
	return out
}
