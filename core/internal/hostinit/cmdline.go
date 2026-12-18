package hostinit

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultVerityDataBlockSize = uint32(4096)
	DefaultVerityHashBlockSize = uint32(4096)
	DefaultBootCommitTimeout   = 90 * time.Second
	DefaultVerityMode          = "restart_on_corruption"
	DefaultStateEncryptMode    = "auto"
)

// BootParams holds the Protos-specific parameters parsed from /proc/cmdline.
type BootParams struct {
	Slot                 string
	VerityRoot           string
	VerityDataBlocks     uint64
	VerityDataBlockSize  uint32
	VerityHashBlockSize  uint32
	VerityHashStartBlock uint64
	VeritySalt           string
	VerityMode           string
	Profile              string
	BootCommitTimeout    time.Duration
	StateEncrypt         string
}

// ParseCmdline extracts Protos boot parameters from a Linux kernel command line string.
func ParseCmdline(raw string) (BootParams, error) {
	p := BootParams{
		VerityDataBlockSize: DefaultVerityDataBlockSize,
		VerityHashBlockSize: DefaultVerityHashBlockSize,
		VerityMode:          DefaultVerityMode,
		Profile:             "prod",
		BootCommitTimeout:   DefaultBootCommitTimeout,
		StateEncrypt:        DefaultStateEncryptMode,
	}

	for _, tok := range splitCmdline(raw) {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		switch k {
		case "protos.slot":
			slot := strings.ToUpper(strings.TrimSpace(v))
			if slot != "A" && slot != "B" {
				return p, fmt.Errorf("invalid protos.slot %q (must be A or B)", v)
			}
			p.Slot = slot
		case "protos.verity_root":
			p.VerityRoot = strings.ToLower(strings.TrimSpace(v))
		case "protos.verity_data_blocks":
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return p, fmt.Errorf("invalid protos.verity_data_blocks %q: %w", v, err)
			}
			p.VerityDataBlocks = n
		case "protos.verity_data_block_size":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil || n == 0 {
				return p, fmt.Errorf("invalid protos.verity_data_block_size %q", v)
			}
			p.VerityDataBlockSize = uint32(n)
		case "protos.verity_hash_block_size":
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil || n == 0 {
				return p, fmt.Errorf("invalid protos.verity_hash_block_size %q", v)
			}
			p.VerityHashBlockSize = uint32(n)
		case "protos.verity_hash_start_block":
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return p, fmt.Errorf("invalid protos.verity_hash_start_block %q: %w", v, err)
			}
			p.VerityHashStartBlock = n
		case "protos.verity_salt":
			p.VeritySalt = strings.ToLower(strings.TrimSpace(v))
		case "protos.verity_mode":
			mode := strings.TrimSpace(v)
			switch mode {
			case "restart_on_corruption", "panic_on_corruption", "ignore_corruption", "eio":
				p.VerityMode = mode
			default:
				return p, fmt.Errorf("invalid protos.verity_mode %q", v)
			}
		case "protos.profile":
			p.Profile = strings.ToLower(strings.TrimSpace(v))
		case "protos.boot_commit_timeout":
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return p, fmt.Errorf("invalid protos.boot_commit_timeout %q", v)
			}
			p.BootCommitTimeout = d
		case "protos.state_encrypt":
			mode := strings.ToLower(strings.TrimSpace(v))
			switch mode {
			case "auto", "required", "off":
				p.StateEncrypt = mode
			default:
				return p, fmt.Errorf("invalid protos.state_encrypt %q (must be auto, required, or off)", v)
			}
		}
	}

	if p.VerityHashStartBlock == 0 && p.VerityDataBlocks > 0 {
		p.VerityHashStartBlock = p.VerityDataBlocks
	}
	return p, nil
}

// ValidateForVerity ensures all parameters needed to mount the dm-verity root are present.
func (p BootParams) ValidateForVerity() error {
	if p.Slot != "A" && p.Slot != "B" {
		return fmt.Errorf("missing or invalid protos.slot: %q", p.Slot)
	}
	if len(p.VerityRoot) != 64 {
		return fmt.Errorf("invalid protos.verity_root length %d (expected 64 hex chars)", len(p.VerityRoot))
	}
	if p.VerityDataBlocks == 0 {
		return fmt.Errorf("protos.verity_data_blocks must be > 0")
	}
	if p.VerityHashStartBlock < p.VerityDataBlocks {
		return fmt.Errorf("protos.verity_hash_start_block (%d) must be >= data blocks (%d)", p.VerityHashStartBlock, p.VerityDataBlocks)
	}
	if p.VeritySalt == "" {
		return fmt.Errorf("protos.verity_salt is required")
	}
	return nil
}

// SlotPartLabel returns the GPT partition label for the active slot ("PROTOS-OS-A" or "PROTOS-OS-B").
func (p BootParams) SlotPartLabel() string {
	return SlotPartLabel(p.Slot)
}

// InactiveSlot returns the opposite slot ("B" for "A", "A" for "B").
func (p BootParams) InactiveSlot() string {
	return InactiveSlot(p.Slot)
}

// SlotPartLabel returns the GPT partition label for slot A or B.
func SlotPartLabel(slot string) string {
	switch strings.ToUpper(strings.TrimSpace(slot)) {
	case "A":
		return "PROTOS-OS-A"
	case "B":
		return "PROTOS-OS-B"
	default:
		return ""
	}
}

// InactiveSlot returns the opposite A/B slot name.
func InactiveSlot(slot string) string {
	switch strings.ToUpper(strings.TrimSpace(slot)) {
	case "A":
		return "B"
	case "B":
		return "A"
	default:
		return ""
	}
}

func splitCmdline(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote
		case !inQuote && (c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
