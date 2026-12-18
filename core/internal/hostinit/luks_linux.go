//go:build linux

package hostinit

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
)

const (
	cryptsetupBin   = "/os/bin/cryptsetup"
	tpm2DevicePath  = "/dev/tpmrm0"
	luksMapperName  = "protosdata"
	luksMapperDev   = "/dev/mapper/" + luksMapperName
)

var luksMagic = []byte{'L', 'U', 'K', 'S', 0xba, 0xbe}

func hasLUKSSuperblock(devPath string) (bool, error) {
	f, err := os.Open(devPath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, len(luksMagic))
	if _, err := f.ReadAt(buf, 0); err != nil {
		return false, err
	}
	return bytes.Equal(buf, luksMagic), nil
}

// OpenOrFormatLUKSState transparently unlocks an existing LUKS2 PROTOSDATA
// partition via TPM2 PCR-7 or, on blank first boot when a TPM2 is present and
// mode != "off", formats PROTOSDATA as LUKS2 sealed to the TPM2 ECC-SRK.
//
// When mode == "auto" and no /dev/tpmrm0 exists (e.g. cloud VMs without vTPM),
// blank disks cleanly fall back to unencrypted Btrfs. Existing LUKS2 partitions
// always fail closed if TPM2 unsealing fails.
func OpenOrFormatLUKSState(devPath string, mode string, logf func(string, ...any)) (blockDev string, encrypted bool, err error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = DefaultStateEncryptMode
	}

	isLUKS, err := hasLUKSSuperblock(devPath)
	if err != nil {
		return "", false, fmt.Errorf("probe LUKS2 header on %s: %w", devPath, err)
	}
	isBtrfs, err := hasBtrfsSuperblock(devPath)
	if err != nil {
		return "", false, fmt.Errorf("probe Btrfs header on %s: %w", devPath, err)
	}

	hasTPM := pathExists(tpm2DevicePath)
	hasCryptsetup := pathExists(cryptsetupBin)

	// Case 1: Already encrypted with LUKS2 — always unlock via TPM2 (never overwrite).
	if isLUKS {
		if !hasTPM {
			return "", false, fmt.Errorf("%s is LUKS2-encrypted but %s is unavailable", devPath, tpm2DevicePath)
		}
		if !hasCryptsetup {
			return "", false, fmt.Errorf("%s is LUKS2-encrypted but %s is missing from OS image", devPath, cryptsetupBin)
		}
		if err := unlockLUKSState(devPath, logf); err != nil {
			return "", false, err
		}
		return luksMapperDev, true, nil
	}

	// Case 2: Existing unencrypted Btrfs partition.
	if isBtrfs {
		if mode == "required" {
			return "", false, fmt.Errorf("protos.state_encrypt=required but %s contains unencrypted Btrfs", devPath)
		}
		return devPath, false, nil
	}

	// Case 3: Blank first boot.
	if mode == "off" {
		return devPath, false, nil
	}
	if !hasTPM || !hasCryptsetup {
		if mode == "required" {
			return "", false, fmt.Errorf("protos.state_encrypt=required but tpm2=%v cryptsetup=%v", hasTPM, hasCryptsetup)
		}
		logf("note: /dev/tpmrm0 unavailable (tpm2=%v cryptsetup=%v); formatting %s without LUKS2", hasTPM, hasCryptsetup, devPath)
		return devPath, false, nil
	}

	if err := formatAndOpenLUKSState(devPath, logf); err != nil {
		if mode == "required" {
			return "", false, err
		}
		// Never leave a half-formatted LUKS header silently; if cryptsetup failed before
		// formatting, fail loudly rather than silently downgrading security on TPM2 hosts.
		return "", false, err
	}
	return luksMapperDev, true, nil
}

func formatAndOpenLUKSState(devPath string, logf func(string, ...any)) error {
	_ = os.MkdirAll("/run/cryptsetup", 0700)

	volumeKey := make([]byte, 32)
	if _, err := rand.Read(volumeKey); err != nil {
		return fmt.Errorf("generate LUKS2 random key: %w", err)
	}
	defer zeroBytes(volumeKey)

	tpm, err := linuxtpm.Open(tpm2DevicePath)
	if err != nil {
		return fmt.Errorf("open %s: %w", tpm2DevicePath, err)
	}
	tok, err := SealKeyWithTPM(tpm, volumeKey, []uint{TPM2DefaultPCR})
	_ = tpm.Close()
	if err != nil {
		return fmt.Errorf("seal LUKS2 key to TPM2: %w", err)
	}
	tokJSON, err := tok.MarshalJSONBytes()
	if err != nil {
		return err
	}

	logf("first boot with TPM2: formatting %s as LUKS2 (aes-xts-plain64, PCR %v sealed)", devPath, tok.PCRs)
	if out, err := runCryptsetup(volumeKey,
		"luksFormat",
		"--type", "luks2",
		"--cipher", "aes-xts-plain64",
		"--key-size", "512",
		"--hash", "sha256",
		"--pbkdf", "pbkdf2",
		"--pbkdf-force-iterations", "1000",
		"--batch-mode",
		"--disable-locks",
		"--key-file", "-",
		devPath,
	); err != nil {
		return fmt.Errorf("cryptsetup luksFormat %s: %w (output: %s)", devPath, err, strings.TrimSpace(string(out)))
	}

	if out, err := runCryptsetup(tokJSON,
		"token", "import",
		"--token-id", "0",
		"--disable-locks",
		devPath,
	); err != nil {
		return fmt.Errorf("cryptsetup token import %s: %w (output: %s)", devPath, err, strings.TrimSpace(string(out)))
	}

	if out, err := runCryptsetup(volumeKey,
		"open",
		"--type", "luks2",
		"--disable-locks",
		"--key-file", "-",
		devPath,
		luksMapperName,
	); err != nil {
		return fmt.Errorf("cryptsetup open %s: %w (output: %s)", devPath, err, strings.TrimSpace(string(out)))
	}
	logf("opened TPM2-sealed LUKS2 state volume at %s", luksMapperDev)
	return nil
}

func unlockLUKSState(devPath string, logf func(string, ...any)) error {
	_ = os.MkdirAll("/run/cryptsetup", 0700)
	if pathExists(luksMapperDev) {
		return nil
	}

	out, err := runCryptsetupStdout(nil, "token", "export", "--token-id", "0", "--disable-locks", devPath)
	if err != nil {
		return fmt.Errorf("cryptsetup token export %s: %w", devPath, err)
	}
	tok, err := ParseTPM2LUKSToken(out)
	if err != nil {
		return fmt.Errorf("parse LUKS2 TPM2 token from %s: %w", devPath, err)
	}

	tpm, err := linuxtpm.Open(tpm2DevicePath)
	if err != nil {
		return fmt.Errorf("open %s: %w", tpm2DevicePath, err)
	}
	volumeKey, err := UnsealKeyWithTPM(tpm, tok)
	_ = tpm.Close()
	if err != nil {
		return fmt.Errorf("unseal LUKS2 key from TPM2: %w", err)
	}
	defer zeroBytes(volumeKey)

	if openOut, err := runCryptsetup(volumeKey,
		"open",
		"--type", "luks2",
		"--disable-locks",
		"--key-file", "-",
		devPath,
		luksMapperName,
	); err != nil {
		return fmt.Errorf("cryptsetup open %s: %w (output: %s)", devPath, err, strings.TrimSpace(string(openOut)))
	}
	logf("unlocked TPM2-sealed LUKS2 state volume at %s (PCR %v verified)", luksMapperDev, tok.PCRs)
	return nil
}

// ResizeLUKSState grows the active dm-crypt mapping to match an enlarged PROTOSDATA partition.
func ResizeLUKSState(logf func(string, ...any)) error {
	if !pathExists(luksMapperDev) || !pathExists(cryptsetupBin) {
		return nil
	}
	out, err := runCryptsetup(nil, "resize", "--disable-locks", luksMapperName)
	if err != nil {
		return fmt.Errorf("cryptsetup resize %s: %w (output: %s)", luksMapperName, err, strings.TrimSpace(string(out)))
	}
	logf("resized LUKS2 mapping %s to match grown partition", luksMapperDev)
	return nil
}

// CloseLUKSState cleanly closes /dev/mapper/protosdata on shutdown/reboot after unmounting /state.
func CloseLUKSState(logf func(string, ...any)) {
	if !pathExists(luksMapperDev) || !pathExists(cryptsetupBin) {
		return
	}
	if out, err := runCryptsetup(nil, "close", "--disable-locks", luksMapperName); err != nil {
		logf("warn: cryptsetup close %s: %v (%s)", luksMapperName, err, strings.TrimSpace(string(out)))
	}
}

func runCryptsetup(stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command(cryptsetupBin, args...)
	// Disable udev sync checks since Protos Linux Server intentionally has no udevd.
	cmd.Env = append(os.Environ(), "DM_DISABLE_UDEV=1")
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	return cmd.CombinedOutput()
}

func runCryptsetupStdout(stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command(cryptsetupBin, args...)
	cmd.Env = append(os.Environ(), "DM_DISABLE_UDEV=1")
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
