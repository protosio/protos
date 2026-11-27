package apic

import (
	"errors"
	"testing"

	networkmodule "github.com/protosio/protos/internal/network/module"
)

func TestAppURL(t *testing.T) {
	cases := []struct {
		ip   string
		port int
		want string
	}{
		{"10.42.0.17", 0, "http://10.42.0.17/"},
		{"10.42.0.17", 80, "http://10.42.0.17/"},
		{"10.42.0.17", 8080, "http://10.42.0.17:8080/"},
		{"fd00:1234::17", 80, "http://[fd00:1234::17]/"},
		{"fd00:1234::17", 3000, "http://[fd00:1234::17]:3000/"},
	}
	for _, c := range cases {
		if got := appURL(c.ip, c.port); got != c.want {
			t.Errorf("appURL(%q, %d) = %q, want %q", c.ip, c.port, got, c.want)
		}
	}
	for _, blank := range []string{"", " ", "<nil>"} {
		if got := appURL(blank, 80); got != "" {
			t.Fatalf("appURL(%q) = %q, want empty", blank, got)
		}
	}
}

func TestAppReachability(t *testing.T) {
	up := networkmodule.State{Up: true, WireGuardPeers: []networkmodule.WireGuardPeerState{{AllowedIPs: []string{"10.42.1.0/24"}}}}
	cases := []struct {
		name      string
		ip        string
		state     networkmodule.State
		have      bool
		err       error
		reachable bool
		reason    string
	}{
		{"no address", "", up, true, nil, false, "The app has no mesh address yet"},
		{"no mesh here", "10.42.1.5", up, false, nil, false, "This device does not run the mesh network"},
		{"state error", "10.42.1.5", up, true, errors.New("boom"), false, "The mesh network state is unavailable: boom"},
		{"mesh off", "10.42.1.5", networkmodule.State{}, true, nil, false, "The mesh network is off on this device"},
		{"peer covers", "10.42.1.5", up, true, nil, true, "Reachable over the mesh"},
		{"route covers", "10.43.0.9", networkmodule.State{Up: true, Routes: []networkmodule.RouteState{{Destination: "10.43.0.0/16"}}}, true, nil, true, "Reachable over the mesh"},
		{"default route ignored", "10.44.0.9", networkmodule.State{Up: true, Routes: []networkmodule.RouteState{{Destination: "default"}}}, true, nil, false, "No route to the app's machine yet"},
		{"not covered", "10.50.0.1", up, true, nil, false, "No route to the app's machine yet"},
	}
	for _, c := range cases {
		reachable, reason := appReachability(c.ip, c.state, c.have, c.err)
		if reachable != c.reachable || reason != c.reason {
			t.Errorf("%s: got (%v, %q), want (%v, %q)", c.name, reachable, reason, c.reachable, c.reason)
		}
	}
}
