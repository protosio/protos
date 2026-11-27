package apic

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"

	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/user"
)

func testDeviceKey(t *testing.T, seed byte) (publicKey string, peerID string) {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(append(make([]byte, 31), seed))
	publicKey = base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
	peerID, err := pcrypto.PeerIDFromPublicKeyString(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	return publicKey, peerID
}

func TestBuildPeopleGroupsDevicesAndPresence(t *testing.T) {
	macKey, macPeer := testDeviceKey(t, 1)
	phoneKey, phonePeer := testDeviceKey(t, 2)
	laptopKey, _ := testDeviceKey(t, 3)
	ziaKey, _ := testDeviceKey(t, 4)
	identities := []user.DeviceIdentity{
		{DeviceID: "d-zia", DeviceName: "zia-laptop", PublicKey: ziaKey, UserID: "u-zia", Username: "zia", UserName: "Zia"},
		{DeviceID: "d-laptop", DeviceName: "laptop", PublicKey: laptopKey, UserID: "u-me", Username: "me", UserName: "Me"},
		{DeviceID: "d-phone", DeviceName: "phone", PublicKey: phoneKey, UserID: "u-me", Username: "me", UserName: "Me"},
		{DeviceID: "d-mac", DeviceName: "mac", PublicKey: macKey, UserID: "u-me", Username: "me", UserName: "Me"},
	}
	people := buildPeople(identities, "u-me", presence{self: macPeer, online: map[string]bool{phonePeer: true}})
	if len(people) != 2 || !people[0].GetYou() || people[0].GetUsername() != "me" || people[1].GetYou() {
		t.Fatalf("people = %+v, want you first then zia", people)
	}
	devices := people[0].GetDevices()
	if len(devices) != 3 || devices[0].GetName() != "mac" || !devices[0].GetThisDevice() || devices[1].GetName() != "phone" || !devices[1].GetOnline() || devices[2].GetOnline() {
		t.Fatalf("devices = %+v, want this mac, online phone, offline laptop", devices)
	}
	if people[0].GetDevicesOnline() != 2 || people[1].GetDevicesOnline() != 0 {
		t.Fatalf("online counts = %d, %d", people[0].GetDevicesOnline(), people[1].GetDevicesOnline())
	}
}
