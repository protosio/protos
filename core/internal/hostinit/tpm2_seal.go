package hostinit

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport"
)

const (
	TPM2TokenType    = "protos-tpm2"
	TPM2TokenVersion = 1
	TPM2DefaultPCR   = uint(7) // UEFI Secure Boot state; survives A/B OS OTA upgrades
	TPM2PCRBankSHA256 = "sha256"
)

// TPM2LUKSToken is the standard LUKS2 JSON token stored inside the PROTOSDATA
// LUKS2 header containing the TPM2 ECC-SRK-sealed volume passphrase.
type TPM2LUKSToken struct {
	Type      string   `json:"type"`
	Keyslots  []string `json:"keyslots"`
	Version   int      `json:"version"`
	PCRBank   string   `json:"pcr_bank"`
	PCRs      []uint   `json:"pcrs"`
	PCRDigest string   `json:"pcr_digest"`
	SRKAlg    string   `json:"srk_alg"`
	Public    string   `json:"public"`
	Private   string   `json:"private"`
}

func (t TPM2LUKSToken) Validate() error {
	if strings.TrimSpace(t.Type) != TPM2TokenType {
		return fmt.Errorf("unexpected LUKS2 token type %q (want %q)", t.Type, TPM2TokenType)
	}
	if t.Version != TPM2TokenVersion {
		return fmt.Errorf("unsupported LUKS2 TPM2 token version %d", t.Version)
	}
	if strings.ToLower(strings.TrimSpace(t.PCRBank)) != TPM2PCRBankSHA256 {
		return fmt.Errorf("unsupported TPM2 PCR bank %q (want sha256)", t.PCRBank)
	}
	if len(t.PCRs) == 0 {
		return fmt.Errorf("TPM2 token has empty PCR list")
	}
	for _, pcr := range t.PCRs {
		if pcr > 23 {
			return fmt.Errorf("TPM2 PCR index %d out of range [0..23]", pcr)
		}
	}
	if raw, err := hex.DecodeString(strings.TrimSpace(t.PCRDigest)); err != nil || len(raw) != sha256.Size {
		return fmt.Errorf("invalid TPM2 pcr_digest")
	}
	if strings.TrimSpace(t.Public) == "" || strings.TrimSpace(t.Private) == "" {
		return fmt.Errorf("TPM2 token is missing sealed public/private blobs")
	}
	if _, err := base64.StdEncoding.DecodeString(t.Public); err != nil {
		return fmt.Errorf("invalid base64 in TPM2 token public blob: %w", err)
	}
	if _, err := base64.StdEncoding.DecodeString(t.Private); err != nil {
		return fmt.Errorf("invalid base64 in TPM2 token private blob: %w", err)
	}
	return nil
}

func (t TPM2LUKSToken) MarshalJSONBytes() ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(t)
}

func ParseTPM2LUKSToken(raw []byte) (TPM2LUKSToken, error) {
	var tok TPM2LUKSToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return TPM2LUKSToken{}, fmt.Errorf("parse LUKS2 TPM2 token JSON: %w", err)
	}
	if err := tok.Validate(); err != nil {
		return TPM2LUKSToken{}, err
	}
	return tok, nil
}

// ComputePCRSelection builds a TCG PC-Client SHA-256 TPMLPCRSelection for pcrs.
func ComputePCRSelection(pcrs []uint) (tpm2.TPMLPCRSelection, []uint, error) {
	if len(pcrs) == 0 {
		pcrs = []uint{TPM2DefaultPCR}
	}
	seen := make(map[uint]struct{}, len(pcrs))
	sorted := make([]uint, 0, len(pcrs))
	for _, p := range pcrs {
		if p > 23 {
			return tpm2.TPMLPCRSelection{}, nil, fmt.Errorf("PCR %d out of range [0..23]", p)
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		sorted = append(sorted, p)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	sel := tpm2.TPMLPCRSelection{
		PCRSelections: []tpm2.TPMSPCRSelection{
			{
				Hash:      tpm2.TPMAlgSHA256,
				PCRSelect: tpm2.PCClientCompatible.PCRs(sorted...),
			},
		},
	}
	return sel, sorted, nil
}

// ComputePCRPolicyDigest calculates the deterministic TPM 2.0 SHA-256 PolicyPCR
// authorization digest for the given PCR indices and composite PCR digest.
func ComputePCRPolicyDigest(pcrs []uint, pcrDigest []byte) ([]byte, error) {
	if len(pcrDigest) != sha256.Size {
		return nil, fmt.Errorf("expected 32-byte SHA-256 PCR digest, got %d", len(pcrDigest))
	}
	sel, _, err := ComputePCRSelection(pcrs)
	if err != nil {
		return nil, err
	}
	calc, err := tpm2.NewPolicyCalculator(tpm2.TPMAlgSHA256)
	if err != nil {
		return nil, fmt.Errorf("new TPM2 policy calculator: %w", err)
	}
	cmd := tpm2.PolicyPCR{
		PcrDigest: tpm2.TPM2BDigest{Buffer: append([]byte(nil), pcrDigest...)},
		Pcrs:      sel,
	}
	if err := cmd.Update(calc); err != nil {
		return nil, fmt.Errorf("compute PolicyPCR digest: %w", err)
	}
	return append([]byte(nil), calc.Hash().Digest...), nil
}

// SealKeyWithTPM seals secret (e.g. a 32-byte random LUKS2 passphrase) under the
// TPM2's deterministic ECC-P256 Storage Primary Key (SRK) bound to the current
// SHA-256 PCR values (defaulting to PCR 7: UEFI Secure Boot state).
func SealKeyWithTPM(t transport.TPM, secret []byte, pcrs []uint) (TPM2LUKSToken, error) {
	if t == nil {
		return TPM2LUKSToken{}, fmt.Errorf("TPM2 transport is nil")
	}
	if len(secret) == 0 || len(secret) > 128 {
		return TPM2LUKSToken{}, fmt.Errorf("invalid TPM2 seal secret length %d", len(secret))
	}
	sel, sortedPCRs, err := ComputePCRSelection(pcrs)
	if err != nil {
		return TPM2LUKSToken{}, err
	}

	readRsp, err := tpm2.PCRRead{PCRSelectionIn: sel}.Execute(t)
	if err != nil {
		return TPM2LUKSToken{}, fmt.Errorf("TPM2_PCR_Read: %w", err)
	}
	if len(readRsp.PCRValues.Digests) != len(sortedPCRs) {
		return TPM2LUKSToken{}, fmt.Errorf("TPM2_PCR_Read returned %d digests, expected %d", len(readRsp.PCRValues.Digests), len(sortedPCRs))
	}
	pcrHasher := sha256.New()
	for _, d := range readRsp.PCRValues.Digests {
		pcrHasher.Write(d.Buffer)
	}
	pcrDigest := pcrHasher.Sum(nil)

	authPolicy, err := ComputePCRPolicyDigest(sortedPCRs, pcrDigest)
	if err != nil {
		return TPM2LUKSToken{}, err
	}

	srkRsp, err := tpm2.CreatePrimary{
		PrimaryHandle: tpm2.TPMRHOwner,
		InPublic:      tpm2.New2B(tpm2.ECCSRKTemplate),
	}.Execute(t)
	if err != nil {
		return TPM2LUKSToken{}, fmt.Errorf("TPM2_CreatePrimary(ECC-SRK): %w", err)
	}
	defer func() {
		_, _ = tpm2.FlushContext{FlushHandle: srkRsp.ObjectHandle}.Execute(t)
	}()

	createRsp, err := tpm2.Create{
		ParentHandle: tpm2.NamedHandle{
			Handle: srkRsp.ObjectHandle,
			Name:   srkRsp.Name,
		},
		InSensitive: tpm2.TPM2BSensitiveCreate{
			Sensitive: &tpm2.TPMSSensitiveCreate{
				Data: tpm2.NewTPMUSensitiveCreate(&tpm2.TPM2BSensitiveData{
					Buffer: append([]byte(nil), secret...),
				}),
			},
		},
		InPublic: tpm2.New2B(tpm2.TPMTPublic{
			Type:    tpm2.TPMAlgKeyedHash,
			NameAlg: tpm2.TPMAlgSHA256,
			ObjectAttributes: tpm2.TPMAObject{
				FixedTPM:            true,
				FixedParent:         true,
				SensitiveDataOrigin: false,
				UserWithAuth:        false,
				AdminWithPolicy:     true,
				NoDA:                true,
			},
			AuthPolicy: tpm2.TPM2BDigest{Buffer: authPolicy},
		}),
	}.Execute(t)
	if err != nil {
		return TPM2LUKSToken{}, fmt.Errorf("TPM2_Create(sealed key): %w", err)
	}

	pubBytes := tpm2.Marshal(createRsp.OutPublic)
	privBytes := tpm2.Marshal(createRsp.OutPrivate)
	tok := TPM2LUKSToken{
		Type:      TPM2TokenType,
		Keyslots:  []string{"0"},
		Version:   TPM2TokenVersion,
		PCRBank:   TPM2PCRBankSHA256,
		PCRs:      sortedPCRs,
		PCRDigest: hex.EncodeToString(pcrDigest),
		SRKAlg:    "ecc-p256",
		Public:    base64.StdEncoding.EncodeToString(pubBytes),
		Private:   base64.StdEncoding.EncodeToString(privBytes),
	}
	if err := tok.Validate(); err != nil {
		return TPM2LUKSToken{}, err
	}
	return tok, nil
}

// UnsealKeyWithTPM loads the sealed object from tok under the TPM2 ECC-SRK and
// unseals the LUKS2 volume passphrase using a live PolicyPCR session.
func UnsealKeyWithTPM(t transport.TPM, tok TPM2LUKSToken) ([]byte, error) {
	if t == nil {
		return nil, fmt.Errorf("TPM2 transport is nil")
	}
	if err := tok.Validate(); err != nil {
		return nil, err
	}
	pcrDigest, err := hex.DecodeString(strings.TrimSpace(tok.PCRDigest))
	if err != nil {
		return nil, fmt.Errorf("decode pcr_digest: %w", err)
	}
	sel, _, err := ComputePCRSelection(tok.PCRs)
	if err != nil {
		return nil, err
	}

	pubRaw, err := base64.StdEncoding.DecodeString(tok.Public)
	if err != nil {
		return nil, fmt.Errorf("decode TPM2 public blob: %w", err)
	}
	privRaw, err := base64.StdEncoding.DecodeString(tok.Private)
	if err != nil {
		return nil, fmt.Errorf("decode TPM2 private blob: %w", err)
	}
	outPub, err := tpm2.Unmarshal[tpm2.TPM2BPublic](pubRaw)
	if err != nil {
		return nil, fmt.Errorf("unmarshal TPM2 public blob: %w", err)
	}
	outPriv, err := tpm2.Unmarshal[tpm2.TPM2BPrivate](privRaw)
	if err != nil {
		return nil, fmt.Errorf("unmarshal TPM2 private blob: %w", err)
	}

	srkRsp, err := tpm2.CreatePrimary{
		PrimaryHandle: tpm2.TPMRHOwner,
		InPublic:      tpm2.New2B(tpm2.ECCSRKTemplate),
	}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM2_CreatePrimary(ECC-SRK): %w", err)
	}
	defer func() {
		_, _ = tpm2.FlushContext{FlushHandle: srkRsp.ObjectHandle}.Execute(t)
	}()

	loadRsp, err := tpm2.Load{
		ParentHandle: tpm2.NamedHandle{
			Handle: srkRsp.ObjectHandle,
			Name:   srkRsp.Name,
		},
		InPrivate: *outPriv,
		InPublic:  *outPub,
	}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM2_Load(sealed key): %w", err)
	}
	defer func() {
		_, _ = tpm2.FlushContext{FlushHandle: loadRsp.ObjectHandle}.Execute(t)
	}()

	policySess := tpm2.Policy(tpm2.TPMAlgSHA256, 16, func(tpm transport.TPM, handle tpm2.TPMISHPolicy, _ tpm2.TPM2BNonce) error {
		_, pErr := tpm2.PolicyPCR{
			PolicySession: handle,
			PcrDigest:     tpm2.TPM2BDigest{Buffer: pcrDigest},
			Pcrs:          sel,
		}.Execute(tpm)
		return pErr
	})

	unsealRsp, err := tpm2.Unseal{
		ItemHandle: tpm2.AuthHandle{
			Handle: loadRsp.ObjectHandle,
			Name:   loadRsp.Name,
			Auth:   policySess,
		},
	}.Execute(t)
	if err != nil {
		return nil, fmt.Errorf("TPM2_Unseal (PCR %v policy check failed or wrong TPM): %w", tok.PCRs, err)
	}
	return append([]byte(nil), unsealRsp.OutData.Buffer...), nil
}
