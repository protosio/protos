package apic

import (
	"context"
	"net"
	"sort"
	"strconv"
	"strings"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/network"
	networkmodule "github.com/protosio/protos/internal/network/module"
)

// The overview and app reachability are the clients' home summary. They are
// computed here so every client (macOS, iOS, CLI) shows the same answer to
// "can I open this app from this device, and is my mesh healthy".

// localNetworkState reads this device's mesh network once for a request.
func (b *Backend) localNetworkState(ctx context.Context) (networkmodule.State, bool, error) {
	if b.protosClient == nil || b.protosClient.NetworkControl == nil {
		return networkmodule.State{}, false, nil
	}
	state, err := b.protosClient.NetworkControl.NetworkState(ctx)
	return state, true, err
}

// appURL is where this device opens an app: its mesh address over HTTP.
func appURL(ip string, port int) string {
	addr := net.ParseIP(strings.TrimSpace(ip))
	if addr == nil {
		return ""
	}
	host := addr.String()
	if addr.To4() == nil {
		host = "[" + host + "]"
	}
	if port > 0 && port != 80 {
		host += ":" + strconv.Itoa(port)
	}
	return "http://" + host + "/"
}

// appReachability says whether this device can reach ip over the mesh now,
// and why in words a person understands.
func appReachability(ip string, state networkmodule.State, haveControl bool, stateErr error) (bool, string) {
	addr := net.ParseIP(strings.TrimSpace(ip))
	switch {
	case addr == nil:
		return false, "The app has no mesh address yet"
	case !haveControl:
		return false, "This device does not run the mesh network"
	case stateErr != nil:
		return false, "The mesh network state is unavailable: " + stateErr.Error()
	case !state.Up:
		return false, "The mesh network is off on this device"
	}
	if ipCovered(addr, state) {
		return true, "Reachable over the mesh"
	}
	return false, "No route to the app's machine yet"
}

// ipCovered reports whether a WireGuard peer, an address or a route of
// state covers addr.
func ipCovered(addr net.IP, state networkmodule.State) bool {
	contains := func(cidr string) bool {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" || cidr == "default" {
			return false
		}
		if !strings.Contains(cidr, "/") {
			return net.ParseIP(cidr).Equal(addr)
		}
		_, n, err := net.ParseCIDR(cidr)
		return err == nil && n.Contains(addr)
	}
	for _, peer := range state.WireGuardPeers {
		for _, allowed := range peer.AllowedIPs {
			if contains(allowed) {
				return true
			}
		}
	}
	for _, a := range state.Addresses {
		if contains(a.CIDR) {
			return true
		}
	}
	for _, r := range state.Routes {
		if contains(r.Destination) {
			return true
		}
	}
	return false
}

// GetOverview summarises the organisation for the clients' home screen.
// Parts that cannot be read are left empty rather than failing the whole
// summary.
func (b *Backend) GetOverview(ctx context.Context, _ *pbApic.GetOverviewRequest) (*pbApic.GetOverviewResponse, error) {
	out := &pbApic.Overview{}
	if organisation, err := db.EnsureOrganisation(b.protosClient.DB, db.DefaultOrganisationName); err == nil {
		out.OrganisationName = organisation.Name
	} else {
		log.Debugf("overview: organisation: %s", err.Error())
	}

	apps, err := b.GetApps(ctx, &pbApic.GetAppsRequest{})
	if err != nil {
		log.Debugf("overview: apps: %s", err.Error())
	} else {
		out.Apps = apps.GetApps()
	}
	appsOn := map[string][]string{}
	for _, app := range out.Apps {
		appsOn[app.GetInstanceName()] = append(appsOn[app.GetInstanceName()], app.GetName())
	}

	// This device's exit route, by machine name.
	if routes, err := network.GetExitRoutes(b.protosClient.DB); err == nil {
		if device, err := b.protosClient.Manager.GetCurrentDevice(); err == nil {
			for _, route := range routes {
				if route.DeviceID == device.ID && route.DesiredStatus != "" && route.DesiredStatus != "disabled" {
					out.ExitRouteMachine = orDefault(b.exitRouteToProto(route).GetInstanceName(), route.InstanceID)
				}
			}
		}
	}

	if instances, err := b.GetInstances(ctx, &pbApic.GetInstancesRequest{}); err != nil {
		log.Debugf("overview: instances: %s", err.Error())
	} else {
		for _, inst := range instances.GetInstances() {
			names := appsOn[inst.GetName()]
			sort.Strings(names)
			out.Machines = append(out.Machines, &pbApic.OverviewMachine{
				Name:        inst.GetName(),
				Provider:    inst.GetCloudName(),
				CloudType:   inst.GetCloudType(),
				Location:    inst.GetLocation(),
				State:       orDefault(inst.GetProviderStatus(), inst.GetStatus()),
				AdminApi:    inst.GetAdminApiReachability(),
				SyncRouted:  inst.GetReplicationRouted(),
				PublicIp:    inst.GetPublicIp(),
				ExitCapable: strings.TrimSpace(inst.GetPublicIp()) != "",
				IsExitRoute: out.ExitRouteMachine != "" && out.ExitRouteMachine == inst.GetName(),
				Local:       strings.Contains(strings.ToLower(inst.GetCloudType()), "local"),
				Apps:        names,
			})
		}
	}

	if people, err := b.ListPeople(ctx, &pbApic.ListPeopleRequest{}); err == nil {
		out.PeopleTotal = int32(len(people.GetPeople()))
		for _, person := range people.GetPeople() {
			out.DevicesTotal += int32(len(person.GetDevices()))
			out.DevicesOnline += person.GetDevicesOnline()
		}
	}
	if tasks, err := b.GetTasks(ctx, &pbApic.GetTasksRequest{Status: "running"}); err == nil {
		out.TasksRunning = int32(len(tasks.GetTasks()))
	}

	if state, have, err := b.localNetworkState(ctx); have && err == nil {
		out.NetworkUp = state.Up
		out.NetworkMessage = strings.Join(state.Messages, "; ")
	} else if err != nil {
		out.NetworkMessage = err.Error()
	} else {
		out.NetworkMessage = "This device does not run the mesh network"
	}

	if status, ok := b.protosClient.DB.SwarmionStatus(ctx); ok {
		out.PeersRouted = int32(len(status.RoutedPeers))
		out.PeersTotal = int32(len(status.ParticipatingPeers))
		out.EpochSeq = status.ActiveEpoch.EpochSeq
		if !status.Head.Commit.IsZero() {
			out.HeadCommit = status.Head.Commit.String()
		} else if !status.Head.Root.IsZero() {
			out.HeadCommit = status.Head.Root.String()
		}
	}
	if sm, err := b.spacesManager(); err == nil {
		if cont, err := sm.GetContinuityStatus(ctx, ""); err == nil {
			out.ResilienceScore = int32(cont.ResilienceScore)
			out.ResilienceHeadline = cont.Headline
			out.SwarmfsBytes = cont.SwarmFSBytes
		}
	}
	if cm, err := b.chatManager(); err == nil {
		if threads, err := cm.ListThreads(ctx, ""); err == nil {
			var pending int32
			for _, th := range threads {
				if msgs, err := cm.ListMessages(ctx, th.ID); err == nil {
					for _, msg := range msgs {
						if msg.ApprovalStatus == "pending" {
							pending++
						}
					}
				}
			}
			out.PendingApprovals = pending
		}
	}
	return &pbApic.GetOverviewResponse{Overview: out}, nil
}

func orDefault(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}
