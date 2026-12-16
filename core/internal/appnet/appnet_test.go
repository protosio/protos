package appnet

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/protosio/protos/internal/pcrypto"
)

func TestPreferredPortAndNaming(t *testing.T) {
	p1 := PreferredPort("app-alpha")
	p2 := PreferredPort("app-alpha")
	if p1 != p2 {
		t.Fatalf("PreferredPort not deterministic: %d vs %d", p1, p2)
	}
	if p1 < PortRangeStart || p1 >= PortRangeStart+PortRangeSpan {
		t.Fatalf("port %d out of expected range", p1)
	}

	if got := SanitizeNSName("wg-", "my.app/1"); got != "wg-my-app-1" {
		t.Fatalf("unexpected SanitizeNSName: %q", got)
	}
	long := SanitizeNSName("app-", "this-is-a-very-long-application-identifier-exceeding-48-characters")
	if len(long) > 48 {
		t.Fatalf("SanitizeNSName exceeded 48 chars: %q (%d)", long, len(long))
	}

	short := ShortTempIfaceName("pwg", "this-is-a-very-long-application-identifier")
	if len(short) > 15 {
		t.Fatalf("ShortTempIfaceName exceeded 15-char Linux IFNAMSIZ: %q (%d)", short, len(short))
	}
}

func TestIdentityFromKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	k := &pcrypto.Key{Pub: pub, Priv: priv}
	ipv6, wgPub, err := IdentityFromKey(k)
	if err != nil {
		t.Fatalf("IdentityFromKey: %v", err)
	}
	if !ipv6.Is6() || ipv6.AsSlice()[0] != 0x02 {
		t.Fatalf("expected Yggdrasil-derived 02xx:: IPv6 address, got %s", ipv6)
	}
	if wgPub != k.PublicWG() {
		t.Fatalf("WG public key mismatch")
	}
}
