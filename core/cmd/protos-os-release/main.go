// protos-os-release signs and FastCDC/BLAKE3-indexes a built Protos Linux Server
// slot image + UKI into an osota Store, and can serve it over Noise-encrypted
// go-libp2p (/protos/os-ota/0.0.1) as a P2P delta OTA seeder node.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/protosio/protos/internal/osota"
)

type buildMeta struct {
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

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: protos-os-release <keygen|publish|seed> [flags]\n")
		os.Exit(2)
	}
	sub := os.Args[1]
	switch sub {
	case "keygen":
		runKeygen(os.Args[2:])
	case "publish":
		runPublish(os.Args[2:])
	case "seed":
		runSeed(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", sub)
		os.Exit(2)
	}
}

func runKeygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	privOut := fs.String("priv", "", "output path for Ed25519 private key (base64 seed)")
	pubOut := fs.String("pub", "", "output path for Ed25519 public key (base64)")
	_ = fs.Parse(args)
	if *privOut == "" || *pubOut == "" {
		fmt.Fprintln(os.Stderr, "keygen requires --priv and --pub")
		os.Exit(2)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fatal("GenerateKey: %v", err)
	}
	_ = os.MkdirAll(filepath.Dir(*privOut), 0755)
	_ = os.MkdirAll(filepath.Dir(*pubOut), 0755)
	if err := os.WriteFile(*privOut, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0600); err != nil {
		fatal("write priv: %v", err)
	}
	if err := os.WriteFile(*pubOut, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0644); err != nil {
		fatal("write pub: %v", err)
	}
	fmt.Printf("generated Ed25519 OS release keypair: pub=%s\n", base64.StdEncoding.EncodeToString(pub))
}

func runPublish(args []string) {
	fs := flag.NewFlagSet("publish", flag.ExitOnError)
	metaPath := fs.String("meta", "", "path to build-os.sh *.meta.json")
	privPath := fs.String("priv", "", "path to Ed25519 private key seed (base64)")
	storeDir := fs.String("store", "", "osota store directory")
	copyChunks := fs.Bool("copy-chunks", false, "copy chunks into store instead of indexing backing files")
	_ = fs.Parse(args)

	if *metaPath == "" || *privPath == "" || *storeDir == "" {
		fmt.Fprintln(os.Stderr, "publish requires --meta, --priv, and --store")
		os.Exit(2)
	}
	_, _, _, err := publishRelease(*metaPath, *privPath, *storeDir, *copyChunks)
	if err != nil {
		fatal("%v", err)
	}
}

func runSeed(args []string) {
	fs := flag.NewFlagSet("seed", flag.ExitOnError)
	metaPath := fs.String("meta", "", "path to build-os.sh *.meta.json")
	privPath := fs.String("priv", "", "path to Ed25519 private key seed (base64)")
	storeDir := fs.String("store", "", "osota store directory")
	listenPort := fs.Int("port", 19401, "TCP listen port for libp2p seeder")
	infoOut := fs.String("info-out", "", "optional JSON output file describing peer_id, port, pub_key, version")
	_ = fs.Parse(args)

	if *metaPath == "" || *privPath == "" || *storeDir == "" {
		fmt.Fprintln(os.Stderr, "seed requires --meta, --priv, and --store")
		os.Exit(2)
	}

	provider, sr, pubKeyB64, err := publishRelease(*metaPath, *privPath, *storeDir, false)
	if err != nil {
		fatal("publish for seeding: %v", err)
	}

	privKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		fatal("generate libp2p key: %v", err)
	}
	h, err := libp2p.New(
		libp2p.Identity(privKey),
		libp2p.ListenAddrStrings(fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", *listenPort)),
	)
	if err != nil {
		fatal("start libp2p seeder: %v", err)
	}
	defer h.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h.SetStreamHandler(osota.ProtocolID, func(s network.Stream) {
		defer s.Close()
		provider.HandleStream(ctx, s)
	})

	info := map[string]any{
		"peer_id":          h.ID().String(),
		"port":             *listenPort,
		"release_pub_key":  pubKeyB64,
		"version":          sr.Manifest.Version,
		"arch":             sr.Manifest.Arch,
		"slot_total_bytes": sr.Manifest.SlotTotalBytes,
		"uki_total_bytes":  sr.Manifest.UKITotalBytes,
		"verity_root_hash": sr.Manifest.VerityRootHash,
	}
	infoBytes, _ := json.MarshalIndent(info, "", "  ")
	if *infoOut != "" {
		if err := os.WriteFile(*infoOut, append(infoBytes, '\n'), 0644); err != nil {
			fatal("write info-out: %v", err)
		}
	}
	fmt.Printf("[os-seeder] listening peer_id=%s port=%d version=%s arch=%s slot_bytes=%d\n",
		h.ID(), *listenPort, sr.Manifest.Version, sr.Manifest.Arch, sr.Manifest.SlotTotalBytes)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	chunks, servedBytes := provider.ServedStats()
	fmt.Printf("[os-seeder] stopping: served_chunks=%d served_bytes=%d\n", chunks, servedBytes)
}

func publishRelease(metaPath, privPath, storeDir string, copyChunks bool) (*osota.Provider, osota.SignedRelease, string, error) {
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, osota.SignedRelease{}, "", fmt.Errorf("read meta %s: %w", metaPath, err)
	}
	var m buildMeta
	if err := json.Unmarshal(rawMeta, &m); err != nil {
		return nil, osota.SignedRelease{}, "", fmt.Errorf("parse meta %s: %w", metaPath, err)
	}
	metaDir := filepath.Dir(metaPath)
	slotPath := filepath.Join(metaDir, m.SlotImage)
	ukiPath := filepath.Join(metaDir, m.UKIName)

	seedB64, err := os.ReadFile(privPath)
	if err != nil {
		return nil, osota.SignedRelease{}, "", fmt.Errorf("read priv key: %w", err)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(seedB64)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, osota.SignedRelease{}, "", fmt.Errorf("invalid Ed25519 seed in %s", privPath)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	store, err := osota.NewStore(storeDir)
	if err != nil {
		return nil, osota.SignedRelease{}, "", err
	}
	provider := osota.NewProvider(store)

	var slotEntries, ukiEntries []osota.ChunkEntry
	var slotIdxH, slotFullH, ukiIdxH, ukiFullH [32]byte
	var slotBytes, ukiBytes uint64

	if copyChunks {
		slotEntries, slotIdxH, slotFullH, slotBytes, err = store.IngestFile(slotPath)
		if err != nil {
			return nil, osota.SignedRelease{}, "", err
		}
		ukiEntries, ukiIdxH, ukiFullH, ukiBytes, err = store.IngestFile(ukiPath)
		if err != nil {
			return nil, osota.SignedRelease{}, "", err
		}
	} else {
		slotEntries, slotIdxH, slotFullH, slotBytes, err = provider.IndexBackingFile(slotPath)
		if err != nil {
			return nil, osota.SignedRelease{}, "", err
		}
		ukiEntries, ukiIdxH, ukiFullH, ukiBytes, err = provider.IndexBackingFile(ukiPath)
		if err != nil {
			return nil, osota.SignedRelease{}, "", err
		}
	}

	mf := osota.ReleaseManifest{
		SchemaVersion:      osota.ReleaseSchemaVersion,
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
	sr, err := osota.SignRelease(mf, priv)
	if err != nil {
		return nil, osota.SignedRelease{}, "", err
	}
	if err := store.PutRelease(sr); err != nil {
		return nil, osota.SignedRelease{}, "", err
	}
	fmt.Printf("[os-release] published signed release %s (%s): slot=%d bytes (%d chunks), uki=%d bytes (%d chunks)\n",
		m.Version, m.Arch, slotBytes, len(slotEntries), ukiBytes, len(ukiEntries))
	return provider, sr, base64.StdEncoding.EncodeToString(pub), nil
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "protos-os-release: "+format+"\n", args...)
	os.Exit(1)
}
