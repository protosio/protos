// Package vault provides sovereign envelope encryption for Protos secrets
// (cloud provider API tokens, app private keys, recovery artifacts).
//
// Every secret is encrypted with a fresh random 256-bit DEK under
// XChaCha20-Poly1305, and the DEK is wrapped individually for each authorized
// recipient device using ephemeral X25519 ECDH + HKDF-SHA256 + XChaCha20-Poly1305.
// Unauthorized peers and agents see only opaque ciphertext in Swarmion.
package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/protosio/protos/internal/pcrypto"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
)

const (
	CurrentVersion = 1
	hkdfInfoWrap   = "protos-vault-wrap-v1"
)

var (
	ErrNoRecipients   = errors.New("vault: at least one recipient public key is required")
	ErrNotAuthorized  = errors.New("vault: local device key is not an authorized recipient")
	ErrInvalidEnvelope = errors.New("vault: invalid encrypted envelope")
)

// Envelope is the JSON-serializable multi-recipient encrypted secret stored in
// Swarmion SQL columns (such as cloud_providers.auth or apps.encrypted_key_envelope).
type Envelope struct {
	VaultVersion int                       `json:"vault_version"`
	Sealed       bool                      `json:"sealed"`
	Algorithm    string                    `json:"algorithm"`
	Nonce        string                    `json:"nonce"`
	Ciphertext   string                    `json:"ciphertext"`
	Recipients   map[string]RecipientShare `json:"recipients"`
}

// RecipientShare holds the DEK wrapped for one authorized recipient Ed25519
// device key (indexed by base64 Ed25519 public key).
type RecipientShare struct {
	EphemeralPublicKey string `json:"ephemeral_public_key"`
	Nonce              string `json:"nonce"`
	WrappedDEK         string `json:"wrapped_dek"`
}

// Seal encrypts plaintext to every unique Ed25519 base64 public key in
// recipientPubKeys.
func Seal(plaintext []byte, recipientPubKeys []string) (Envelope, error) {
	unique := uniqueNonEmpty(recipientPubKeys)
	if len(unique) == 0 {
		return Envelope{}, ErrNoRecipients
	}

	dek := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return Envelope{}, fmt.Errorf("vault: generate DEK: %w", err)
	}
	aead, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return Envelope{}, fmt.Errorf("vault: init payload AEAD: %w", err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return Envelope{}, fmt.Errorf("vault: generate payload nonce: %w", err)
	}
	ciphertext := aead.Seal(nil, nonce, plaintext, []byte("protos-vault-payload-v1"))

	recipients := make(map[string]RecipientShare, len(unique))
	for _, pubB64 := range unique {
		rcptCurve, err := pcrypto.ConvertPublicEd25519ToCurve25519(pubB64)
		if err != nil {
			return Envelope{}, fmt.Errorf("vault: convert recipient key: %w", err)
		}
		share, err := wrapDEK(dek, rcptCurve[:], pubB64)
		if err != nil {
			return Envelope{}, err
		}
		recipients[pubB64] = share
	}

	return Envelope{
		VaultVersion: CurrentVersion,
		Sealed:       true,
		Algorithm:    "x25519-hkdf-sha256-xchacha20poly1305",
		Nonce:        base64.StdEncoding.EncodeToString(nonce),
		Ciphertext:   base64.StdEncoding.EncodeToString(ciphertext),
		Recipients:   recipients,
	}, nil
}

// Unseal decrypts env using localKey if localKey's public key is present in
// env.Recipients.
func Unseal(env Envelope, localKey *pcrypto.Key) ([]byte, error) {
	if localKey == nil {
		return nil, ErrNotAuthorized
	}
	if !env.Sealed || env.VaultVersion != CurrentVersion || len(env.Recipients) == 0 {
		return nil, ErrInvalidEnvelope
	}
	pubB64 := localKey.PublicString()
	share, ok := env.Recipients[pubB64]
	if !ok {
		return nil, ErrNotAuthorized
	}
	privWG := localKey.PrivateWG()
	dek, err := unwrapDEK(share, privWG[:], pubB64)
	if err != nil {
		return nil, fmt.Errorf("vault: unwrap DEK: %w", err)
	}
	aead, err := chacha20poly1305.NewX(dek)
	if err != nil {
		return nil, fmt.Errorf("vault: init payload AEAD: %w", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil || len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, ErrInvalidEnvelope
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	plaintext, err := aead.Open(nil, nonce, ct, []byte("protos-vault-payload-v1"))
	if err != nil {
		return nil, fmt.Errorf("vault: decrypt payload: %w", err)
	}
	return plaintext, nil
}

// SealJSON marshals payload to JSON and seals it into a JSON-encoded Envelope.
func SealJSON(payload any, recipientPubKeys []string) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("vault: marshal payload: %w", err)
	}
	env, err := Seal(raw, recipientPubKeys)
	if err != nil {
		return nil, err
	}
	return json.Marshal(env)
}

// IsSealedJSON reports whether raw JSON bytes contain a sealed Vault Envelope.
func IsSealedJSON(raw []byte) bool {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return false
	}
	return env.Sealed && env.VaultVersion == CurrentVersion && env.Ciphertext != "" && len(env.Recipients) > 0
}

// UnsealJSON unseals a JSON-encoded Envelope into dst.
func UnsealJSON(raw []byte, localKey *pcrypto.Key, dst any) error {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnvelope, err)
	}
	plain, err := Unseal(env, localKey)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, dst)
}

// RecipientCount returns how many recipient device keys can unseal raw.
func RecipientCount(raw []byte) int {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil || !env.Sealed {
		return 0
	}
	return len(env.Recipients)
}

func wrapDEK(dek []byte, recipientCurvePub []byte, recipientID string) (RecipientShare, error) {
	var ephPriv [curve25519.ScalarSize]byte
	if _, err := io.ReadFull(rand.Reader, ephPriv[:]); err != nil {
		return RecipientShare{}, fmt.Errorf("vault: generate ephemeral key: %w", err)
	}
	ephPub, err := curve25519.X25519(ephPriv[:], curve25519.Basepoint)
	if err != nil {
		return RecipientShare{}, fmt.Errorf("vault: derive ephemeral pub: %w", err)
	}
	shared, err := curve25519.X25519(ephPriv[:], recipientCurvePub)
	if err != nil {
		return RecipientShare{}, fmt.Errorf("vault: ECDH: %w", err)
	}
	wrapKey, err := deriveWrapKey(shared, ephPub, recipientID)
	if err != nil {
		return RecipientShare{}, err
	}
	aead, err := chacha20poly1305.NewX(wrapKey)
	if err != nil {
		return RecipientShare{}, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return RecipientShare{}, err
	}
	wrapped := aead.Seal(nil, nonce, dek, []byte(recipientID))
	return RecipientShare{
		EphemeralPublicKey: base64.StdEncoding.EncodeToString(ephPub),
		Nonce:              base64.StdEncoding.EncodeToString(nonce),
		WrappedDEK:         base64.StdEncoding.EncodeToString(wrapped),
	}, nil
}

func unwrapDEK(share RecipientShare, localCurvePriv []byte, recipientID string) ([]byte, error) {
	ephPub, err := base64.StdEncoding.DecodeString(share.EphemeralPublicKey)
	if err != nil || len(ephPub) != curve25519.PointSize {
		return nil, ErrInvalidEnvelope
	}
	shared, err := curve25519.X25519(localCurvePriv, ephPub)
	if err != nil {
		return nil, err
	}
	wrapKey, err := deriveWrapKey(shared, ephPub, recipientID)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(wrapKey)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(share.Nonce)
	if err != nil || len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, ErrInvalidEnvelope
	}
	wrapped, err := base64.StdEncoding.DecodeString(share.WrappedDEK)
	if err != nil {
		return nil, ErrInvalidEnvelope
	}
	return aead.Open(nil, nonce, wrapped, []byte(recipientID))
}

func deriveWrapKey(shared, ephPub []byte, recipientID string) ([]byte, error) {
	r := hkdf.New(sha256.New, shared, ephPub, []byte(hkdfInfoWrap+"|"+recipientID))
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}

func uniqueNonEmpty(keys []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
