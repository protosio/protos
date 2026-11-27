package apic

import (
	"context"
	"fmt"
	"sort"
	"strings"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/user"
)

// ListPeople lists everyone in the organisation with their devices, and
// which devices are online now.
func (b *Backend) ListPeople(ctx context.Context, in *pbApic.ListPeopleRequest) (*pbApic.ListPeopleResponse, error) {
	if b.protosClient == nil || b.protosClient.Manager == nil {
		return nil, fmt.Errorf("the user manager is not available")
	}
	identities, err := b.protosClient.Manager.GetDeviceIdentities()
	if err != nil {
		return nil, err
	}
	return &pbApic.ListPeopleResponse{People: buildPeople(identities, b.currentUserID(), b.onlinePeers(ctx))}, nil
}

func (b *Backend) currentUserID() string {
	if current, err := b.protosClient.Manager.GetCurrentUser(); err == nil && current != nil {
		return current.ID
	}
	return ""
}

// onlinePeers are the peers this device exchanges writes with now, plus this
// device itself.
func (b *Backend) onlinePeers(ctx context.Context) presence {
	p := presence{online: map[string]bool{}}
	if b.protosClient.P2PManager != nil {
		p.self = strings.TrimSpace(b.protosClient.P2PManager.PeerID())
	}
	if status, ok := b.protosClient.DB.SwarmionStatus(ctx); ok {
		if p.self == "" {
			p.self = status.PeerID
		}
		for _, peer := range status.RoutedPeers {
			p.online[peer] = true
		}
	}
	return p
}

type presence struct {
	self   string
	online map[string]bool
}

// buildPeople groups device identities by person: you first, then by name.
func buildPeople(identities []user.DeviceIdentity, currentUserID string, p presence) []*pbApic.Person {
	byID := map[string]*pbApic.Person{}
	var people []*pbApic.Person
	for _, identity := range identities {
		person := byID[identity.UserID]
		if person == nil {
			person = &pbApic.Person{Id: identity.UserID, Username: identity.Username, Name: identity.UserName,
				You: identity.UserID != "" && identity.UserID == currentUserID, Disabled: identity.UserDisabled}
			byID[identity.UserID] = person
			people = append(people, person)
		}
		if identity.DeviceID == "" {
			continue
		}
		peerID, _ := pcrypto.PeerIDFromPublicKeyString(identity.PublicKey)
		device := &pbApic.PersonDevice{Id: identity.DeviceID, Name: identity.DeviceName, PeerId: peerID,
			ThisDevice: peerID != "" && peerID == p.self}
		device.Online = device.ThisDevice || (peerID != "" && p.online[peerID])
		if device.Online {
			person.DevicesOnline++
		}
		person.Devices = append(person.Devices, device)
	}
	for _, person := range people {
		sort.SliceStable(person.Devices, func(i, j int) bool {
			a, b := person.Devices[i], person.Devices[j]
			if a.ThisDevice != b.ThisDevice {
				return a.ThisDevice
			}
			if a.Online != b.Online {
				return a.Online
			}
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		})
	}
	sort.SliceStable(people, func(i, j int) bool {
		if people[i].You != people[j].You {
			return people[i].You
		}
		return strings.ToLower(orDefault(people[i].Name, people[i].Username)) < strings.ToLower(orDefault(people[j].Name, people[j].Username))
	})
	return people
}
