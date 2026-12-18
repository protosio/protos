package main

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	apic "github.com/protosio/protos/apic/proto"
	"github.com/urfave/cli/v2"
)

var selectedProvisioner string
var selectedProvisionerLocation string
var protosVersion string
var devImg string
var machineType string
var ip string

var cmdInstance *cli.Command = &cli.Command{
	Name:  "instance",
	Usage: "Manage Protos instances",
	Subcommands: []*cli.Command{
		{
			Name:  "ls",
			Usage: "List instances",
			Action: func(c *cli.Context) error {
				return listInstances()
			},
		},
		{
			Name:      "info",
			ArgsUsage: "<name>",
			Usage:     "Display information about an instance",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}
				return infoInstance(name)
			},
		},
		{
			Name:      "deploy",
			ArgsUsage: "<name>",
			Usage:     "Deploy a new Protos instance",
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:        "provisioner",
					Usage:       "Specify which `PROVISIONER` to deploy the instance on",
					Required:    true,
					Destination: &selectedProvisioner,
				},
				&cli.StringFlag{
					Name:        "location",
					Usage:       "Specify one of the supported `LOCATION`s to deploy the instance in",
					Required:    true,
					Destination: &selectedProvisionerLocation,
				},
				&cli.StringFlag{
					Name:        "version",
					Usage:       "Specify Protosd `VERSION` to deploy",
					Required:    false,
					Destination: &protosVersion,
				},
				&cli.StringFlag{
					Name:        "devimg",
					Usage:       "Use a dev image uploaded to your provisioner account",
					Required:    false,
					Destination: &devImg,
				},
				&cli.StringFlag{
					Name:        "type",
					Usage:       "Specify machine type `TYPE` to deploy. Get it from 'provisioner info' subcommand",
					Required:    true,
					Destination: &machineType,
				},
			},
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return deployInstance(name, selectedProvisioner, selectedProvisionerLocation, protosVersion, machineType, devImg)
			},
		},
		{
			Name:      "delete",
			ArgsUsage: "<name>",
			Usage:     "Delete instance",
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:  "local",
					Usage: "Deletes the instance from the db and ignores any cloud resources",
				},
			},
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}
				local := c.Bool("local")
				return deleteInstance(name, local)
			},
		},
		{
			Name:      "start",
			ArgsUsage: "<name>",
			Usage:     "Power on instance",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}
				return startInstance(name)
			},
		},
		{
			Name:      "stop",
			ArgsUsage: "<name>",
			Usage:     "Power off instance",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}
				return stopInstance(name)
			},
		},
		{
			Name:      "key",
			ArgsUsage: "<name>",
			Usage:     "Prints to stdout the SSH key associated with the instance",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}
				return getInstanceKey(name)
			},
		},
		{
			Name:      "init",
			ArgsUsage: "<instance name> <ip>",
			Usage:     "Initiate an instance",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				ip := c.Args().Get(1)
				if ip == "" {
					return showSubcommandHelp(c)
				}
				return instanceInit(name, ip)
			},
		},
		{
			Name:      "update",
			ArgsUsage: "<id>",
			Usage:     "Update instance details",
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:        "ip",
					Required:    true,
					Destination: &ip,
				},
			},
			Action: func(c *cli.Context) error {
				id := c.Args().Get(0)
				if id == "" {
					return showSubcommandHelp(c)
				}

				return updateInstance(id, ip)
			},
		},
		{
			Name:      "os-version",
			Aliases:   []string{"os-upgrade"},
			ArgsUsage: "[instance name]",
			Usage:     "Set desired Protos OS version for an instance (or all instances with --all)",
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:     "version",
					Usage:    "Desired Protos OS `VERSION` (e.g. 0.2.0)",
					Required: true,
				},
				&cli.StringFlag{
					Name:  "url",
					Usage: "Optional fallback HTTPS base `URL` for OS release artifacts",
				},
				&cli.BoolFlag{
					Name:  "all",
					Usage: "Apply desired OS version to all instances in the cluster",
				},
			},
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if !c.Bool("all") && name == "" {
					return showSubcommandHelp(c)
				}
				if c.Bool("all") {
					name = ""
				}
				return setInstanceOSVersion(name, c.String("version"), c.String("url"))
			},
		},
		{
			Name:      "logs",
			ArgsUsage: "<instance name>",
			Usage:     "Pulls and displays Protos logs for instance",
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:     "f",
					Usage:    "Follow logs",
					Required: false,
					Value:    false,
				},
			},
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return getInstanceLogs(name)
			},
		},
	},
}

//
// Instance methods
//

func listInstances() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.GetInstances(ctx, &apic.GetInstancesRequest{})
	if err != nil {
		return err
	}

	w := new(tabwriter.Writer)
	w.Init(os.Stdout, 0, 0, 2, ' ', 0)

	defer w.Flush()

	fmt.Fprintf(w, " %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t", "ID", "Name", "Public IP", "Internal IP", "Provisioner", "Location", "Desired OS", "Status")
	fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t", "----", "----", "---------", "-----------", "-----", "--------", "----------", "------")
	for _, instance := range resp.Instances {
		fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t", instance.VmId, instance.Name, instance.PublicIp, instance.InternalIp, instance.CloudName, instance.Location, emptyDefault(instance.GetDesiredOsVersion(), "-"), instance.Status)
	}
	fmt.Fprint(w, "\n")
	return nil
}

func infoInstance(instanceName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.GetInstance(ctx, &apic.GetInstanceRequest{Name: instanceName})
	if err != nil {
		return fmt.Errorf("could not retrieve instance '%s': %w", instanceName, err)
	}
	instance := resp.Instance

	fmt.Printf("Name: %s\n", instance.Name)
	fmt.Printf("VM ID: %s\n", instance.VmId)
	fmt.Printf("Public Key: %s\n", instance.PublicKey)
	fmt.Printf("Public Key (wireguard): %s\n", instance.PublicKeyWireguard)
	fmt.Printf("Public IP: %s\n", instance.PublicIp)
	fmt.Printf("Internal IP: %s\n", instance.InternalIp)
	fmt.Printf("Provisioner type: %s\n", instance.CloudType)
	fmt.Printf("Provisioner name: %s\n", instance.CloudName)
	fmt.Printf("Architecture: %s\n", instance.Architecture)
	fmt.Printf("Location: %s\n", instance.Location)
	fmt.Printf("Protosd version: %s\n", instance.ProtosVersion)
	if desired := instance.GetDesiredOsVersion(); desired != "" {
		fmt.Printf("Desired OS version: %s\n", desired)
	}
	if rtResp, rtErr := client.GetRuntimeState(ctx, &apic.GetRuntimeStateRequest{Instance: instanceName}); rtErr == nil && rtResp.GetState() != nil {
		st := rtResp.GetState()
		if st.GetOsVersion() != "" || st.GetOsActiveSlot() != "" {
			fmt.Printf("OS version: %s (slot=%s committed=%t)\n",
				emptyDefault(st.GetOsVersion(), "unknown"),
				emptyDefault(st.GetOsActiveSlot(), "n/a"),
				st.GetOsBootCommitted(),
			)
			if st.GetOsVerityRootHash() != "" {
				fmt.Printf("OS verity root: %s\n", st.GetOsVerityRootHash())
			}
		}
	}
	fmt.Printf("Status: %s\n", instance.Status)
	fmt.Println("Peers:")
	for name, status := range instance.Peers {
		fmt.Printf(" | %s - %s\n", name, status)
	}
	return nil
}

func deployInstance(instanceName string, provisionerName string, provisionerLocation string, protosVersion string, machineType string, devImage string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Second)
	defer cancel()
	resp, err := client.DeployInstance(ctx, &apic.DeployInstanceRequest{Name: instanceName, CloudName: provisionerName, CloudLocation: provisionerLocation, ProtosVersion: protosVersion, MachineType: machineType, DevImg: devImage})
	if err != nil {
		return fmt.Errorf("could not deploy instance '%s': %w", instanceName, err)
	}
	instance := resp.Instance
	fmt.Printf("Name: %s\n", instance.Name)
	fmt.Printf("VM ID: %s\n", instance.VmId)
	fmt.Printf("Public Key: %s\n", instance.PublicKey)
	fmt.Printf("Public Key (wireguard): %s\n", instance.PublicKeyWireguard)
	fmt.Printf("Public IP: %s\n", instance.PublicIp)
	fmt.Printf("Internal IP: %s\n", instance.InternalIp)
	fmt.Printf("Provisioner type: %s\n", instance.CloudType)
	fmt.Printf("Provisioner name: %s\n", instance.CloudName)
	fmt.Printf("Architecture: %s\n", instance.Architecture)
	fmt.Printf("Location: %s\n", instance.Location)
	fmt.Printf("Protosd version: %s\n", instance.ProtosVersion)
	if desired := instance.GetDesiredOsVersion(); desired != "" {
		fmt.Printf("Desired OS version: %s\n", desired)
	}
	if rtResp, rtErr := client.GetRuntimeState(ctx, &apic.GetRuntimeStateRequest{Instance: instanceName}); rtErr == nil && rtResp.GetState() != nil {
		st := rtResp.GetState()
		if st.GetOsVersion() != "" || st.GetOsActiveSlot() != "" {
			fmt.Printf("OS version: %s (slot=%s committed=%t)\n",
				emptyDefault(st.GetOsVersion(), "unknown"),
				emptyDefault(st.GetOsActiveSlot(), "n/a"),
				st.GetOsBootCommitted(),
			)
			if st.GetOsVerityRootHash() != "" {
				fmt.Printf("OS verity root: %s\n", st.GetOsVerityRootHash())
			}
		}
	}
	fmt.Printf("Status: %s\n", instance.Status)
	return nil
}

func deleteInstance(instanceName string, localOnly bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Second)
	defer cancel()
	resp, err := client.RemoveInstance(ctx, &apic.RemoveInstanceRequest{Name: instanceName, LocalOnly: localOnly})
	if err != nil {
		return fmt.Errorf("could not remove instance '%s': %w", instanceName, err)
	}
	if taskID := resp.GetTaskId(); taskID != "" {
		if _, err = followTaskUntilTerminal(ctx, taskID, false); err != nil {
			return err
		}
	}
	return nil
}

func startInstance(instanceName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	defer cancel()
	resp, err := client.StartInstance(ctx, &apic.StartInstanceRequest{Name: instanceName})
	if err != nil {
		return fmt.Errorf("could not start instance '%s': %w", instanceName, err)
	}
	if taskID := resp.GetTaskId(); taskID != "" {
		if _, err = followTaskUntilTerminal(ctx, taskID, false); err != nil {
			return err
		}
	}
	return nil
}

func stopInstance(instanceName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	defer cancel()
	resp, err := client.StopInstance(ctx, &apic.StopInstanceRequest{Name: instanceName})
	if err != nil {
		return fmt.Errorf("could not stop instance '%s': %w", instanceName, err)
	}
	if taskID := resp.GetTaskId(); taskID != "" {
		if _, err = followTaskUntilTerminal(ctx, taskID, false); err != nil {
			return err
		}
	}
	return nil
}

func getInstanceKey(instanceName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.GetInstanceKey(ctx, &apic.GetInstanceKeyRequest{Name: instanceName})
	if err != nil {
		return fmt.Errorf("could not get instance '%s' key: %w", instanceName, err)
	}
	fmt.Print(resp.Key)
	return nil
}

func getInstanceLogs(instanceName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.GetInstanceLogs(ctx, &apic.GetInstanceLogsRequest{Name: instanceName})
	if err != nil {
		return fmt.Errorf("could not get instance '%s' logs: %w", instanceName, err)
	}
	fmt.Print(resp.Logs)
	return nil
}

func instanceInit(instanceName string, ipString string) error {

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, err := client.InitInstance(ctx, &apic.InitInstanceRequest{Name: instanceName, Ip: ipString})
	if err != nil {
		return fmt.Errorf("could not initialize instance '%s' key: %w", instanceName, err)
	}

	return nil
}

func updateInstance(id string, ip string) error {

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.UpdateInstance(ctx, &apic.UpdateInstanceRequest{Id: id, Ip: ip})
	if err != nil {
		return fmt.Errorf("could not update instance '%s': %w", id, err)
	}

	return nil
}

func setInstanceOSVersion(instanceName string, desiredVersion string, releaseURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := client.SetInstanceOSVersion(ctx, &apic.SetInstanceOSVersionRequest{
		Instance:         instanceName,
		DesiredOsVersion: desiredVersion,
		OsReleaseUrl:     releaseURL,
	})
	if err != nil {
		return fmt.Errorf("could not set desired OS version: %w", err)
	}
	target := instanceName
	if target == "" {
		target = "all instances"
	}
	fmt.Printf("Updated desired OS version to %s for %s (%d instance(s): %v)\n",
		desiredVersion, target, len(resp.GetUpdatedInstanceIds()), resp.GetUpdatedInstanceIds())
	return nil
}
