package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/urfave/cli/v2"
)

var cmdOS *cli.Command = &cli.Command{
	Name:  "os",
	Usage: "Manage Protos Linux Server OS releases and OTA status",
	Subcommands: []*cli.Command{
		{
			Name:  "publish",
			Usage: "Sign, BLAKE3 FastCDC-index, and seed a built Protos OS release over libp2p",
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "meta",
					Usage:    "Path to the OS build metadata JSON emitted by os/scripts/build-os.sh",
					Required: true,
				},
				&cli.StringFlag{
					Name:     "key",
					Usage:    "Path to the Ed25519 OS release signing private key",
					Required: true,
				},
				&cli.BoolFlag{
					Name:  "copy-chunks",
					Usage: "Copy FastCDC chunks into the local OTA store instead of serving zero-copy from the build files",
				},
				&cli.BoolFlag{
					Name:  "json",
					Usage: "Print raw JSON",
				},
			},
			Action: func(c *cli.Context) error {
				return publishOSRelease(c.String("meta"), c.String("key"), c.Bool("copy-chunks"), c.Bool("json"))
			},
		},
		{
			Name:      "status",
			ArgsUsage: "[instance]",
			Usage:     "Display active OS version, A/B slot, boot commit state, and dm-verity root hash",
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:  "json",
					Usage: "Print raw JSON",
				},
			},
			Action: func(c *cli.Context) error {
				return showOSStatus(c.Args().Get(0), c.Bool("json"))
			},
		},
	},
}

func publishOSRelease(metaPath, privKeyPath string, copyChunks bool, asJSON bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	resp, err := client.PublishOSRelease(ctx, &pbApic.PublishOSReleaseRequest{
		MetaPath:    strings.TrimSpace(metaPath),
		PrivKeyPath: strings.TrimSpace(privKeyPath),
		CopyChunks:  copyChunks,
	})
	if err != nil {
		return fmt.Errorf("failed to publish OS release: %w", err)
	}
	if asJSON {
		encoded, err := json.MarshalIndent(resp, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(encoded))
		return nil
	}

	fmt.Printf("Published Protos OS release:\n")
	fmt.Printf("  Version:          %s\n", resp.GetVersion())
	fmt.Printf("  Arch:             %s\n", resp.GetArch())
	fmt.Printf("  Signer PublicKey: %s\n", resp.GetSignerPublicKey())
	fmt.Printf("  Verity Root Hash: %s\n", resp.GetVerityRootHash())
	fmt.Printf("  Slot Total Bytes: %d\n", resp.GetSlotTotalBytes())
	fmt.Printf("  UKI Total Bytes:  %d\n", resp.GetUkiTotalBytes())
	return nil
}

func showOSStatus(instance string, asJSON bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rtResp, err := client.GetRuntimeState(ctx, &pbApic.GetRuntimeStateRequest{Instance: strings.TrimSpace(instance)})
	if err != nil {
		return fmt.Errorf("failed to query OS runtime status: %w", err)
	}
	state := rtResp.GetState()
	if state == nil {
		return fmt.Errorf("runtime state response was empty")
	}

	desiredVersion := ""
	if strings.TrimSpace(instance) != "" {
		if instResp, instErr := client.GetInstance(ctx, &pbApic.GetInstanceRequest{Name: strings.TrimSpace(instance)}); instErr == nil && instResp.GetInstance() != nil {
			desiredVersion = instResp.GetInstance().GetDesiredOsVersion()
		}
	}

	if asJSON {
		payload := map[string]any{
			"target":              emptyDefault(instance, "local"),
			"os_version":          state.GetOsVersion(),
			"desired_os_version":  desiredVersion,
			"os_active_slot":      state.GetOsActiveSlot(),
			"os_boot_committed":   state.GetOsBootCommitted(),
			"os_verity_root_hash": state.GetOsVerityRootHash(),
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(encoded))
		return nil
	}

	fmt.Printf("Target:          %s\n", emptyDefault(instance, "local"))
	fmt.Printf("OS Version:      %s\n", emptyDefault(state.GetOsVersion(), "unmanaged"))
	if desiredVersion != "" {
		fmt.Printf("Desired Version: %s\n", desiredVersion)
	}
	fmt.Printf("Active Slot:     %s\n", emptyDefault(state.GetOsActiveSlot(), "n/a"))
	fmt.Printf("Boot Committed:  %t\n", state.GetOsBootCommitted())
	fmt.Printf("Verity Root:     %s\n", emptyDefault(state.GetOsVerityRootHash(), "n/a"))
	return nil
}
