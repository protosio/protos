package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/urfave/cli/v2"
)

var cmdApp *cli.Command = &cli.Command{
	Name:  "app",
	Usage: "Manage applications",
	Subcommands: []*cli.Command{
		{
			Name:  "ls",
			Usage: "List installed applications",
			Action: func(c *cli.Context) error {
				return listApps()
			},
		},
		{
			Name:      "create",
			ArgsUsage: "<name> <installer> <instance-id>",
			Usage:     "Create an application",
			Flags: []cli.Flag{
				&cli.BoolFlag{
					Name:    "state",
					Aliases: []string{"s"},
					Usage:   "add persistent state to app",
				},
			},
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				installerID := c.Args().Get(1)
				if installerID == "" {
					return showSubcommandHelp(c)
				}

				instanceID := c.Args().Get(2)
				if instanceID == "" {
					return showSubcommandHelp(c)
				}

				return createApp(name, installerID, instanceID, c.Bool("state"))
			},
		},
		{
			Name:      "start",
			ArgsUsage: "<name>",
			Usage:     "Start an application",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return startApp(name)
			},
		},
		{
			Name:      "stop",
			ArgsUsage: "<name>",
			Usage:     "Stop an application",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return stopApp(name)
			},
		},
		{
			Name:      "rm",
			ArgsUsage: "<name>",
			Usage:     "Remove an application",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return removeApp(name)
			},
		},
		{
			Name:      "logs",
			ArgsUsage: "<name>",
			Usage:     "Get logs for an application",
			Action: func(c *cli.Context) error {
				name := c.Args().Get(0)
				if name == "" {
					return showSubcommandHelp(c)
				}

				return getAppLogs(name)
			},
		},
		{
			Name:  "grant",
			Usage: "Manage declarative Option-A WireGuard / capability app grants",
			Subcommands: []*cli.Command{
				{
					Name:      "ls",
					ArgsUsage: "[app id or name]",
					Usage:     "List app grants",
					Action: func(c *cli.Context) error {
						return listAppGrants(c.Args().Get(0))
					},
				},
				{
					Name:      "set",
					ArgsUsage: "<app id or name>",
					Usage:     "Grant a subject (app, user, device, or instance) access to an app",
					Flags: []cli.Flag{
						&cli.StringFlag{
							Name:     "subject-kind",
							Usage:    "Subject kind: app, user, device, or instance",
							Required: true,
						},
						&cli.StringFlag{
							Name:     "subject",
							Usage:    "Subject ID (or app name when --subject-kind=app)",
							Required: true,
						},
						&cli.StringFlag{
							Name:  "capability",
							Value: "read_api",
							Usage: "Capability granted to subject",
						},
						&cli.StringFlag{
							Name:  "space",
							Usage: "Optional Space ID scoping the grant",
						},
					},
					Action: func(c *cli.Context) error {
						appRef := c.Args().Get(0)
						if appRef == "" {
							return showSubcommandHelp(c)
						}
						return setAppGrant(appRef, c.String("space"), c.String("subject-kind"), c.String("subject"), c.String("capability"))
					},
				},
				{
					Name:      "rm",
					Aliases:   []string{"revoke"},
					ArgsUsage: "<grant-id>",
					Usage:     "Revoke an app grant by ID",
					Action: func(c *cli.Context) error {
						grantID := c.Args().Get(0)
						if grantID == "" {
							return showSubcommandHelp(c)
						}
						return revokeAppGrant(grantID)
					},
				},
			},
		},
	},
}

func showSubcommandHelp(c *cli.Context) error {
	if err := cli.ShowSubcommandHelp(c); err != nil {
		return err
	}
	return cli.Exit("", 1)
}

func listApps() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.GetApps(ctx, &pbApic.GetAppsRequest{})
	if err != nil {
		return fmt.Errorf("failed to list apps: %w", err)
	}

	w := new(tabwriter.Writer)
	w.Init(os.Stdout, 0, 0, 2, ' ', 0)

	defer w.Flush()

	fmt.Fprintf(w, " %s\t%s\t%s\t%s\t%s\t%s\t", "Name", "ID", "Installer", "Status (desired)", "Instance", "IP")
	fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t", "----", "--", "---------", "-------------", "--------", "--")
	for _, appi := range resp.Apps {
		fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t", appi.Name, appi.Id, appi.Installer, appi.Status, appi.InstanceName, appi.Ip)
	}
	fmt.Fprint(w, "\n")

	return nil
}

func createApp(name string, installerID string, instanceID string, persistence bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.CreateApp(ctx, &pbApic.CreateAppRequest{Name: name, InstallerId: installerID, InstanceId: instanceID, Persistence: persistence})
	if err != nil {
		return fmt.Errorf("failed to run app '%s': %w", name, err)
	}
	return nil
}

func startApp(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.StartApp(ctx, &pbApic.StartAppRequest{Name: name})
	if err != nil {
		return fmt.Errorf("failed to start app '%s': %w", name, err)
	}
	return nil
}

func stopApp(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.StopApp(ctx, &pbApic.StopAppRequest{Name: name})
	if err != nil {
		return fmt.Errorf("failed to stop app '%s': %w", name, err)
	}
	return nil
}

func removeApp(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := client.RemoveApp(ctx, &pbApic.RemoveAppRequest{Name: name})
	if err != nil {
		return fmt.Errorf("failed to remove app '%s': %w", name, err)
	}
	return nil
}

func getAppLogs(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := client.GetAppLogs(ctx, &pbApic.GetAppLogsRequest{Name: name})
	if err != nil {
		return fmt.Errorf("failed to retrieve logs for app '%s': %w", name, err)
	}
	fmt.Println(string(resp.Logs))
	return nil
}

func resolveAppIDByNameOrID(ctx context.Context, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	resp, err := client.GetApps(ctx, &pbApic.GetAppsRequest{})
	if err != nil {
		return ref
	}
	for _, a := range resp.GetApps() {
		if a.GetId() == ref || strings.EqualFold(a.GetName(), ref) {
			return a.GetId()
		}
	}
	return ref
}

func listAppGrants(appRef string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	appID := resolveAppIDByNameOrID(ctx, appRef)
	resp, err := client.ListAppGrants(ctx, &pbApic.ListAppGrantsRequest{AppId: appID})
	if err != nil {
		return fmt.Errorf("failed to list app grants: %w", err)
	}

	w := new(tabwriter.Writer)
	w.Init(os.Stdout, 0, 0, 2, ' ', 0)
	defer w.Flush()

	fmt.Fprintf(w, " %s\t%s\t%s\t%s\t%s\t%s\t", "ID", "App ID", "Space", "Subject Kind", "Subject ID", "Capability")
	fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t", "--", "------", "-----", "------------", "----------", "----------")
	for _, g := range resp.GetGrants() {
		fmt.Fprintf(w, "\n %s\t%s\t%s\t%s\t%s\t%s\t",
			g.GetId(),
			g.GetAppId(),
			emptyDefault(g.GetSpaceId(), "-"),
			g.GetSubjectKind(),
			g.GetSubjectId(),
			g.GetCapability(),
		)
	}
	fmt.Fprint(w, "\n")
	return nil
}

func setAppGrant(appRef, spaceID, subjectKind, subjectRef, capability string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	appID := resolveAppIDByNameOrID(ctx, appRef)
	subjectID := strings.TrimSpace(subjectRef)
	if strings.EqualFold(strings.TrimSpace(subjectKind), "app") {
		subjectID = resolveAppIDByNameOrID(ctx, subjectID)
	}
	resp, err := client.SetAppGrant(ctx, &pbApic.SetAppGrantRequest{
		AppId:       appID,
		SpaceId:     strings.TrimSpace(spaceID),
		SubjectKind: strings.TrimSpace(subjectKind),
		SubjectId:   subjectID,
		Capability:  strings.TrimSpace(capability),
	})
	if err != nil {
		return fmt.Errorf("failed to set app grant: %w", err)
	}
	g := resp.GetGrant()
	fmt.Printf("Granted %s:%s -> app %s (capability=%s id=%s)\n",
		g.GetSubjectKind(), g.GetSubjectId(), g.GetAppId(), g.GetCapability(), g.GetId())
	return nil
}

func revokeAppGrant(grantID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := client.RevokeAppGrant(ctx, &pbApic.RevokeAppGrantRequest{GrantId: strings.TrimSpace(grantID)}); err != nil {
		return fmt.Errorf("failed to revoke app grant '%s': %w", grantID, err)
	}
	fmt.Printf("Revoked app grant %s\n", strings.TrimSpace(grantID))
	return nil
}
