package hostinit

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestParseCmdlineStateEncryptModes(t *testing.T) {
	p, err := ParseCmdline("protos.slot=A")
	if err != nil {
		t.Fatalf("ParseCmdline default: %v", err)
	}
	if p.StateEncrypt != "auto" {
		t.Fatalf("default StateEncrypt = %q, want auto", p.StateEncrypt)
	}

	for _, mode := range []string{"auto", "required", "off"} {
		p, err := ParseCmdline("protos.slot=A protos.state_encrypt=" + mode)
		if err != nil {
			t.Fatalf("ParseCmdline(%s): %v", mode, err)
		}
		if p.StateEncrypt != mode {
			t.Fatalf("StateEncrypt = %q, want %q", p.StateEncrypt, mode)
		}
	}

	if _, err := ParseCmdline("protos.slot=A protos.state_encrypt=bogus"); err == nil {
		t.Fatalf("expected invalid protos.state_encrypt to fail")
	}
}

func TestTPM2LUKSTokenRoundTripAndValidation(t *testing.T) {
	digest := sha256.Sum256(make([]byte, 32))
	tok := TPM2LUKSToken{
		Type:      TPM2TokenType,
		Keyslots:  []string{"0"},
		Version:   TPM2TokenVersion,
		PCRBank:   TPM2PCRBankSHA256,
		PCRs:      []uint{TPM2DefaultPCR},
		PCRDigest: hex.EncodeToString(digest[:]),
		SRKAlg:    "ecc-p256",
		Public:    base64.StdEncoding.EncodeToString([]byte("pub-blob")),
		Private:   base64.StdEncoding.EncodeToString([]byte("priv-blob")),
	}
	raw, err := tok.MarshalJSONBytes()
	if err != nil {
		t.Fatalf("MarshalJSONBytes: %v", err)
	}
	got, err := ParseTPM2LUKSToken(raw)
	if err != nil {
		t.Fatalf("ParseTPM2LUKSToken: %v", err)
	}
	if got.Type != TPM2TokenType || got.PCRDigest != tok.PCRDigest || len(got.PCRs) != 1 || got.PCRs[0] != 7 {
		t.Fatalf("round-trip mismatch: got %+v", got)
	}

	bad := tok
	bad.Type = "systemd-tpm2"
	if err := bad.Validate(); err == nil {
		t.Fatalf("expected wrong token type to fail validation")
	}

	badPCR := tok
	badPCR.PCRs = []uint{25}
	if err := badPCR.Validate(); err == nil {
		t.Fatalf("expected out-of-range PCR index to fail validation")
	}
}

func TestComputePCRPolicyDigestDeterministicAndSensitive(t *testing.T) {
	pcr7Zero := sha256.Sum256(make([]byte, 32))
	pcr7Changed := sha256.Sum256(bytes.Repeat([]byte{0x42}, 32))

	pol1, err := ComputePCRPolicyDigest([]uint{7}, pcr7Zero[:])
	if err != nil {
		t.Fatalf("ComputePCRPolicyDigest: %v", err)
	}
	pol2, err := ComputePCRPolicyDigest([]uint{7}, pcr7Zero[:])
	if err != nil {
		t.Fatalf("ComputePCRPolicyDigest repeat: %v", err)
	}
	if len(pol1) != sha256.Size || !bytes.Equal(pol1, pol2) {
		t.Fatalf("policy digest must be deterministic 32-byte SHA-256")
	}

	pol3, err := ComputePCRPolicyDigest([]uint{7}, pcr7Changed[:])
	if err != nil {
		t.Fatalf("ComputePCRPolicyDigest changed: %v", err)
	}
	if bytes.Equal(pol1, pol3) {
		t.Fatalf("expected policy digest to change when PCR 7 digest changes")
	}

	sel, sorted, err := ComputePCRSelection([]uint{7, 0, 7})
	if err != nil {
		t.Fatalf("ComputePCRSelection: %v", err)
	}
	if len(sorted) != 2 || sorted[0] != 0 || sorted[1] != 7 {
		t.Fatalf("sorted PCRs = %v, want [0 7]", sorted)
	}
	if len(sel.PCRSelections) != 1 || sel.PCRSelections[0].PCRSelect[0] != (1<<0|1<<7) {
		t.Fatalf("unexpected PCRSelect bitmask: %x", sel.PCRSelections[0].PCRSelect)
	}
}
