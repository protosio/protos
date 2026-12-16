package osota

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const ReleaseSchemaVersion = 1

// ReleaseManifest is the canonical metadata payload signed by the Protos OS release key.
// Every byte of both the EROFS+dm-verity slot image and the signed UKI is cryptographically
// bound via BLAKE3 chunk index digests, full-file BLAKE3 hashes, and SHA-256 dm-verity root hash.
type ReleaseManifest struct {
	SchemaVersion      int    `json:"schema_version"`
	Version            string `json:"version"`
	Arch               string `json:"arch"`
	Profile            string `json:"profile"`
	KernelVersion      string `json:"kernel_version"`
	BuiltAt            string `json:"built_at"`
	SlotTotalBytes     uint64 `json:"slot_total_bytes"`
	SlotBLAKE3         string `json:"slot_blake3"`
	SlotChunkCount     uint32 `json:"slot_chunk_count"`
	SlotChunkIndexHash string `json:"slot_chunk_index_blake3"`
	UKITotalBytes      uint64 `json:"uki_total_bytes"`
	UKIBLAKE3          string `json:"uki_blake3"`
	UKIChunkCount      uint32 `json:"uki_chunk_count"`
	UKIChunkIndexHash  string `json:"uki_chunk_index_blake3"`
	VerityRootHash     string `json:"verity_root_hash"`
	VeritySalt         string `json:"verity_salt"`
	VerityDataBlocks   uint64 `json:"verity_data_blocks"`
	VerityDataBlkSize  uint32 `json:"verity_data_block_size"`
	VerityHashBlkSize  uint32 `json:"verity_hash_block_size"`
	SwarmFSScope       string `json:"swarmfs_scope,omitempty"`
	SwarmFSCommit      string `json:"swarmfs_commit,omitempty"`
}

// SignedRelease wraps ReleaseManifest with an Ed25519 signature over its canonical JSON encoding.
type SignedRelease struct {
	Manifest     ReleaseManifest `json:"manifest"`
	SignerPubKey string          `json:"signer_public_key"`
	Signature    string          `json:"signature"`
}

func (m ReleaseManifest) Validate() error {
	if m.SchemaVersion != ReleaseSchemaVersion {
		return fmt.Errorf("unsupported OS release schema version %d", m.SchemaVersion)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("release version is empty")
	}
	if m.Arch != "arm64" && m.Arch != "amd64" {
		return fmt.Errorf("unsupported release arch %q", m.Arch)
	}
	if m.SlotTotalBytes == 0 || m.SlotChunkCount == 0 {
		return fmt.Errorf("release slot image metadata is empty")
	}
	if m.UKITotalBytes == 0 || m.UKIChunkCount == 0 {
		return fmt.Errorf("release UKI metadata is empty")
	}
	for name, h := range map[string]string{
		"slot_blake3":             m.SlotBLAKE3,
		"slot_chunk_index_blake3": m.SlotChunkIndexHash,
		"uki_blake3":              m.UKIBLAKE3,
		"uki_chunk_index_blake3":  m.UKIChunkIndexHash,
		"verity_root_hash":        m.VerityRootHash,
	} {
		if _, err := ParseHex32(h); err != nil {
			return fmt.Errorf("invalid %s: %w", name, err)
		}
	}
	if m.VerityDataBlocks == 0 || strings.TrimSpace(m.VeritySalt) == "" {
		return fmt.Errorf("missing dm-verity blocks or salt")
	}
	return nil
}

// canonicalSignBytes produces the domain-separated payload signed by Ed25519.
func canonicalSignBytes(m ReleaseManifest) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return append([]byte("protos-os-release-v1:"), raw...), nil
}

// SignRelease signs manifest with privKey and returns a verified SignedRelease.
func SignRelease(manifest ReleaseManifest, privKey ed25519.PrivateKey) (SignedRelease, error) {
	if manifest.SchemaVersion == 0 {
		manifest.SchemaVersion = ReleaseSchemaVersion
	}
	if err := manifest.Validate(); err != nil {
		return SignedRelease{}, err
	}
	if len(privKey) != ed25519.PrivateKeySize {
		return SignedRelease{}, fmt.Errorf("invalid ed25519 private key length %d", len(privKey))
	}
	payload, err := canonicalSignBytes(manifest)
	if err != nil {
		return SignedRelease{}, err
	}
	pub := privKey.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(privKey, payload)
	return SignedRelease{
		Manifest:     manifest,
		SignerPubKey: base64.StdEncoding.EncodeToString(pub),
		Signature:    base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// VerifyRelease validates manifest fields, checks that SignerPubKey is in trustedKeys,
// and cryptographically verifies the Ed25519 signature.
func VerifyRelease(sr SignedRelease, trustedKeys []ed25519.PublicKey) error {
	if len(trustedKeys) == 0 {
		return fmt.Errorf("no trusted OS release public keys configured")
	}
	if err := sr.Manifest.Validate(); err != nil {
		return fmt.Errorf("invalid release manifest: %w", err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sr.SignerPubKey))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid signer_public_key")
	}
	pub := ed25519.PublicKey(pubBytes)

	trusted := false
	for _, k := range trustedKeys {
		if k.Equal(pub) {
			trusted = true
			break
		}
	}
	if !trusted {
		return fmt.Errorf("release signer public key is not trusted")
	}

	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sr.Signature))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("invalid release signature encoding")
	}
	payload, err := canonicalSignBytes(sr.Manifest)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, payload, sigBytes) {
		return fmt.Errorf("ed25519 signature verification failed for OS release %s", sr.Manifest.Version)
	}
	return nil
}

func ParseHex32(s string) ([32]byte, error) {
	var out [32]byte
	raw, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(s)))
	if err != nil || len(raw) != 32 {
		return out, fmt.Errorf("expected 64-char hex digest, got %q", s)
	}
	copy(out[:], raw)
	return out, nil
}
