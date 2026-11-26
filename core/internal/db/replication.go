package db

import (
	"context"
	"sort"
	"strings"
)

// Replication priorities are Protos metadata about peers. Swarmion syncs with
// every participating peer of the database scope and has no replication
// policy API, so they only order candidates for logging and diagnostics.

const (
	ReplicationDeviceClassPhone           = "phone"
	ReplicationDeviceClassLocalUserClient = "local_user_client"
	ReplicationDeviceClassUserDevice      = "user_device"
	ReplicationDeviceClassLocalVM         = "local_vm"
	ReplicationDeviceClassCloudVM         = "cloud_vm"
)

var replicationPriorityByDeviceClass = map[string]int{
	ReplicationDeviceClassPhone:           10,
	ReplicationDeviceClassLocalVM:         30,
	ReplicationDeviceClassLocalUserClient: 50,
	ReplicationDeviceClassUserDevice:      50,
	ReplicationDeviceClassCloudVM:         100,
}

type ReplicationCandidate struct {
	PeerID      string
	DeviceClass string
	Priority    int
}

type prioritizedReplicationCandidate struct {
	PeerID      string
	DeviceClass string
	Priority    int
}

func ReplicationPriorityForDeviceClass(deviceClass string) (int, bool) {
	priority, found := replicationPriorityByDeviceClass[normalizeReplicationDeviceClass(deviceClass)]
	return priority, found
}

func DefaultReplicationPriorityForDeviceClass(deviceClass string) int {
	priority, _ := ReplicationPriorityForDeviceClass(deviceClass)
	return priority
}

func ReplicationDeviceClassForUserDeviceName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, marker := range []string{"phone", "iphone", "android", "mobile"} {
		if strings.Contains(name, marker) {
			return ReplicationDeviceClassPhone
		}
	}
	return ReplicationDeviceClassLocalUserClient
}

func DefaultReplicationPriorityForUserDeviceName(name string) int {
	return DefaultReplicationPriorityForDeviceClass(ReplicationDeviceClassForUserDeviceName(name))
}

func ReplicationDeviceClassForMachine(kind string, kindID string) string {
	if normalizeReplicationDeviceClass(kind) == ReplicationDeviceClassLocalVM || strings.EqualFold(kindID, "local_macos") {
		return ReplicationDeviceClassLocalVM
	}
	return normalizeReplicationDeviceClass(kind)
}

func DefaultReplicationPriorityForMachine(kind string, kindID string) int {
	return DefaultReplicationPriorityForDeviceClass(ReplicationDeviceClassForMachine(kind, kindID))
}

func normalizeReplicationDeviceClass(deviceClass string) string {
	deviceClass = strings.ToLower(strings.TrimSpace(deviceClass))
	deviceClass = strings.ReplaceAll(deviceClass, "-", "_")
	switch deviceClass {
	case "phone", "mobile", "ios", "iphone", "android":
		return ReplicationDeviceClassPhone
	case "laptop", "desktop", "workstation", "local", "local_client", "local_user", "local_user_client":
		return ReplicationDeviceClassLocalUserClient
	case "device", "user":
		return ReplicationDeviceClassUserDevice
	case "vm", "localvm", "local_vm":
		return ReplicationDeviceClassLocalVM
	case "cloud", "cloudvm", "cloud_vm", "vps":
		return ReplicationDeviceClassCloudVM
	default:
		return deviceClass
	}
}

// ReconcileReplicationPeers records the replication candidates. Swarmion
// replicates to every participating peer, so there is nothing to apply.
func (db *DB) ReconcileReplicationPeers(ctx context.Context, candidates []ReplicationCandidate) error {
	if db == nil {
		return nil
	}
	prioritized := prioritizedReplicationCandidates(candidates)
	if len(prioritized) > 0 {
		notifyLog.Debugf("swarmion replicates to all participating peers; %d Protos replication candidates kept as metadata", len(prioritized))
	}
	return nil
}

func prioritizedReplicationCandidates(candidates []ReplicationCandidate) []prioritizedReplicationCandidate {
	byPeer := make(map[string]prioritizedReplicationCandidate, len(candidates))
	for _, candidate := range candidates {
		peerID := strings.TrimSpace(candidate.PeerID)
		if peerID == "" {
			continue
		}
		deviceClass := normalizeReplicationDeviceClass(candidate.DeviceClass)
		priority := candidate.Priority
		if priority <= 0 {
			var found bool
			priority, found = ReplicationPriorityForDeviceClass(deviceClass)
			if !found {
				continue
			}
		}
		if priority <= 0 {
			continue
		}
		prioritized := prioritizedReplicationCandidate{
			PeerID:      peerID,
			DeviceClass: deviceClass,
			Priority:    priority,
		}
		if existing, found := byPeer[peerID]; !found || prioritized.Priority > existing.Priority {
			byPeer[peerID] = prioritized
		}
	}

	out := make([]prioritizedReplicationCandidate, 0, len(byPeer))
	for _, candidate := range byPeer {
		out = append(out, candidate)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].PeerID < out[j].PeerID
	})
	return out
}
