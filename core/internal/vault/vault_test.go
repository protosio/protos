package vault_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/vault"
)

func TestSealAndUnsealMultiRecipient(t *testing.T) {
	adminA, err := pcrypto.GetLocalKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adminB, err := pcrypto.GetLocalKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := pcrypto.GetLocalKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	secret := []byte(`{"token":"hcloud_live_super_secret"}`)
	env, err := vault.Seal(secret, []string{adminA.PublicString(), adminB.PublicString()})
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !env.Sealed || len(env.Recipients) != 2 {
		t.Fatalf("unexpected envelope: %+v", env)
	}

	gotA, err := vault.Unseal(env, adminA)
	if err != nil || !bytes.Equal(gotA, secret) {
		t.Fatalf("adminA unseal = %q (%v)", gotA, err)
	}
	gotB, err := vault.Unseal(env, adminB)
	if err != nil || !bytes.Equal(gotB, secret) {
		t.Fatalf("adminB unseal = %q (%v)", gotB, err)
	}
	if _, err := vault.Unseal(env, stranger); !errors.Is(err, vault.ErrNotAuthorized) {
		t.Fatalf("stranger unseal error = %v, want ErrNotAuthorized", err)
	}
}
