// protos-os-release signs and FastCDC/BLAKE3-indexes a built Protos Linux Server
// slot image + UKI into an osota Store, and can serve it over Noise-encrypted
// go-libp2p (/protos/os-ota/0.0.1) as a P2P delta OTA seeder node.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/protosio/protos/internal/osota"
)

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
	store, err := osota.NewStore(storeDir)
	if err != nil {
		return nil, osota.SignedRelease{}, "", err
	}
	provider := osota.NewProvider(store)
	sr, pubB64, err := provider.PublishFromMeta(metaPath, privPath, copyChunks)
	if err != nil {
		return nil, osota.SignedRelease{}, "", err
	}
	fmt.Printf("[os-release] published signed release %s (%s): slot=%d bytes (%d chunks), uki=%d bytes (%d chunks)\n",
		sr.Manifest.Version, sr.Manifest.Arch, sr.Manifest.SlotTotalBytes, sr.Manifest.SlotChunkCount, sr.Manifest.UKITotalBytes, sr.Manifest.UKIChunkCount)
	return provider, sr, pubB64, nil
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "protos-os-release: "+format+"\n", args...)
	os.Exit(1)
}
