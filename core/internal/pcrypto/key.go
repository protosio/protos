package pcrypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/netip"
	"os"
	"path"
	"path/filepath"

	"filippo.io/edwards25519"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/martinlindhe/base36"
	"github.com/mikesmitty/edkey"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/ssh"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

const (
	privateKeyFileName = "protos.key"
	PublicKeyFileName  = "protos.pub"
)

// Key is an SSH key
type Key struct {
	Priv ed25519.PrivateKey
	Pub  ed25519.PublicKey
}

func (k Key) Public() []byte {
	return k.Pub
}

func (k Key) PublicString() string {
	return base64.StdEncoding.EncodeToString(k.Pub)
}

func (k Key) Private() []byte {
	return k.Priv
}

// This code has been straight up copied from yggdrasil's key to address implementation.
// Temporary until I can figure out if I keep it or not
// FIXME: I need to figure out if I keep this or not
func (k Key) IPv6Address() netip.Addr {
	// 128 bit address
	// Begins with prefix
	// Next bit is a 0
	// Next 7 bits, interpreted as a uint, are # of leading 1s in the NodeID
	// Leading 1s and first leading 0 of the NodeID are truncated off
	// The rest is appended to the IPv6 address (truncated to 128 bits total)
	if len(k.Pub) != ed25519.PublicKeySize {
		return netip.Addr{}
	}
	var buf [ed25519.PublicKeySize]byte
	copy(buf[:], k.Pub)
	for idx := range buf {
		buf[idx] = ^buf[idx]
	}
	var addr [16]byte
	var temp = make([]byte, 0, 32)
	done := false
	ones := byte(0)
	bits := byte(0)
	nBits := 0
	for idx := 0; idx < 8*len(buf); idx++ {
		bit := (buf[idx/8] & (0x80 >> byte(idx%8))) >> byte(7-(idx%8))
		if !done && bit != 0 {
			ones++
			continue
		}
		if !done && bit == 0 {
			done = true
			continue // FIXME? this assumes that ones <= 127, probably only worth changing by using a variable length uint64, but that would require changes to the addressing scheme, and I'm not sure ones > 127 is realistic
		}
		bits = (bits << 1) | bit
		nBits++
		if nBits == 8 {
			nBits = 0
			temp = append(temp, bits)
		}
	}
	prefix := [...]byte{0x02}
	copy(addr[:], prefix[:])
	addr[len(prefix)] = ones
	copy(addr[len(prefix)+1:], temp)

	return netip.AddrFrom16(addr)
}

func (k Key) PrivateWG() wgtypes.Key {
	var wgkey wgtypes.Key

	h := sha512.New()
	h.Write(k.Seed())
	out := h.Sum(nil)

	// Magic from the high priests of Crypto (libsodium)
	out[0] &= 248
	out[31] &= 127
	out[31] |= 64
	copy(wgkey[:], out[:curve25519.ScalarSize])

	return wgkey

}

func (k Key) PublicWG() wgtypes.Key {
	return k.PrivateWG().PublicKey()
}

func (k Key) Seed() []byte {
	return k.Priv[:32]
}

func (k Key) EncodePrivateKeytoPEM() string {
	// Get ASN.1 DER format
	privDER := edkey.MarshalED25519PrivateKey(k.Priv)

	// pem.Block
	privBlock := pem.Block{
		Type:    "OPENSSH PRIVATE KEY",
		Headers: nil,
		Bytes:   privDER,
	}

	// Private key in PEM format
	privatePEM := pem.EncodeToMemory(&privBlock)

	return string(privatePEM)
}

// SSHAuth returns an ssh.AuthMethod that can be used to configure an ssh client
func (k Key) SSHAuth() ssh.AuthMethod {
	signer, _ := ssh.NewSignerFromKey(k.Priv)
	return ssh.PublicKeys(signer)
}

// AuthorizedKey return the public key in a format that can be written directly to the ~/.ssh/authorized_keys file
func (k Key) AuthorizedKey() string {
	publicKey, _ := ssh.NewPublicKey(k.Pub)
	return string(ssh.MarshalAuthorizedKey(publicKey))
}

func (k Key) Sign(commit string) (string, error) {
	prvKey, err := crypto.UnmarshalEd25519PrivateKey(k.Private())
	if err != nil {
		return "", err
	}

	sig, err := prvKey.Sign([]byte(commit))
	if err != nil {
		return "", fmt.Errorf("failed to create signature: %w", err)
	}

	return base36.EncodeBytes(sig), nil
}

func (k Key) Verify(commit string, signature string, publicKey string) error {
	// Decode the base64-encoded public key string to bytes
	pubKeyBytes, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return fmt.Errorf("failed to decode public key: %w", err)
	}

	pubKey := ed25519.PublicKey(pubKeyBytes)

	// Decode the base64-encoded signature string to bytes
	signatureBytes := base36.DecodeToBytes(signature)

	// Verify the signature using the public key
	verified := ed25519.Verify(pubKey, []byte(commit), signatureBytes)
	if !verified {
		return fmt.Errorf("verification failed for public key %s commit %s signature %s ", publicKey, commit, signature)
	}

	return nil
}

func (k Key) PublicKey() string {
	return k.PublicString()
}

func (k Key) GetID() string {
	id, err := PeerIDFromPublicKeyBytes(k.Public())
	if err != nil {
		return ""
	}
	return id
}

//
// Module functions
//

func GetLocalKey(workdir string) (*Key, error) {
	key := &Key{}
	privateKeyFilePath := path.Join(workdir, privateKeyFileName)

	// Check if the key file exists
	if _, err := os.Stat(privateKeyFilePath); err == nil {
		// Key file exists, read the file
		keyData, err := os.ReadFile(privateKeyFilePath)
		if err != nil {
			return nil, err
		}

		// Decode PEM block
		block, _ := pem.Decode(keyData)
		if block == nil || block.Type != "PRIVATE KEY" {
			return nil, fmt.Errorf("invalid Protos private key PEM in %s", privateKeyFilePath)
		}

		// Convert PEM block to ed25519.PrivateKey
		key.Priv = ed25519.PrivateKey(block.Bytes)
		if len(key.Priv) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("invalid Protos private key length in %s: got %d bytes, want %d", privateKeyFilePath, len(key.Priv), ed25519.PrivateKeySize)
		}
		key.Pub = key.Priv.Public().(ed25519.PublicKey)
		if len(key.Pub) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("invalid Protos public key length derived from %s: got %d bytes, want %d", privateKeyFilePath, len(key.Pub), ed25519.PublicKeySize)
		}
	} else {
		// Key file does not exist, generate a new key
		publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		key.Priv = privateKey
		key.Pub = publicKey

		// Convert privateKey to PEM block
		privateBlock := &pem.Block{
			Type:  "PRIVATE KEY",
			Bytes: privateKey,
		}
		privatePemData := pem.EncodeToMemory(privateBlock)
		// Write the private PEM block atomically and fsync so Btrfs power loss
		// cannot leave a zero-length key file on first boot.
		err = writeFileAtomicSync(privateKeyFilePath, privatePemData, 0600)
		if err != nil {
			return nil, err
		}
	}

	// write the public key to a file if it does not exist
	publicKeyFilePath := path.Join(workdir, PublicKeyFileName)
	if _, err := os.Stat(publicKeyFilePath); err != nil {
		// Convert privateKey to PEM block
		publicBlock := &pem.Block{
			Type:  "PUBLIC KEY",
			Bytes: key.Pub,
		}
		publicPemData := pem.EncodeToMemory(publicBlock)
		// Write the public PEM block atomically and fsync.
		err = writeFileAtomicSync(publicKeyFilePath, publicPemData, 0600)
		if err != nil {
			return nil, err
		}
	}

	return key, nil
}

func writeFileAtomicSync(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-key-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func CreatePublicKeyFromBase64(base64String string) (Key, error) {
	pubKey, err := base64.StdEncoding.DecodeString(base64String)
	if err != nil {
		return Key{}, fmt.Errorf("failed to decode base64 public key: %w", err)
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return Key{}, fmt.Errorf("invalid ed25519 public key length: got %d bytes, want %d", len(pubKey), ed25519.PublicKeySize)
	}

	return Key{Pub: pubKey}, nil
}

func PeerIDFromPublicKeyString(publicKey string) (string, error) {
	key, err := CreatePublicKeyFromBase64(publicKey)
	if err != nil {
		return "", err
	}
	return PeerIDFromPublicKeyBytes(key.Public())
}

func PeerIDFromPublicKeyBytes(publicKey []byte) (string, error) {
	if len(publicKey) != ed25519.PublicKeySize {
		return "", fmt.Errorf("invalid ed25519 public key length: got %d bytes, want %d", len(publicKey), ed25519.PublicKeySize)
	}
	pubKey, err := crypto.UnmarshalEd25519PublicKey(publicKey)
	if err != nil {
		return "", fmt.Errorf("decode libp2p public key: %w", err)
	}
	peerID, err := peer.IDFromPublicKey(pubKey)
	if err != nil {
		return "", fmt.Errorf("derive peer id from public key: %w", err)
	}
	return peerID.String(), nil
}

func ConvertPublicEd25519ToCurve25519(base64String string) (wgtypes.Key, error) {

	pubKey, err := base64.StdEncoding.DecodeString(base64String)
	if err != nil {
		return wgtypes.Key{}, fmt.Errorf("failed to decode base64 public key: %w", err)
	}

	var pubkey wgtypes.Key
	edPoint, err := new(edwards25519.Point).SetBytes(pubKey)
	if err != nil {
		return pubkey, fmt.Errorf("failed to convert public Ed25519 key to WG public key: %w", err)
	}

	copy(pubkey[:], edPoint.BytesMontgomery())
	return pubkey, nil
}
