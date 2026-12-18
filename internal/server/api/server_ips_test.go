package api

import (
	"testing"

	"probe/internal/protocol"
	"probe/internal/server/hub"
	"probe/internal/server/store"
)

func TestAdminIPsAfterMove(t *testing.T) {
	s := store.Server{LastIP: "192.0.2.1", LastIPv4: "192.0.2.2", LastIPv6: "2001:db8::1"}
	for _, tc := range []struct {
		name   string
		state  hub.State
		v4, v6 string
	}{
		{"pending", hub.State{Online: true, IP: "192.0.2.3"}, "192.0.2.3", ""},
		{"legacy", hub.State{Online: true, IP: "2001:db8::2", Host: &protocol.HostInfo{}}, "", "2001:db8::2"},
		{"v4 only", hub.State{Online: true, IP: "192.0.2.3", Host: &protocol.HostInfo{IPv4: "192.0.2.4"}}, "192.0.2.4", ""},
		{"dual stack", hub.State{Online: true, IP: "192.0.2.3", Host: &protocol.HostInfo{IPv6: "2001:db8::3"}}, "192.0.2.3", "2001:db8::3"},
		{"offline", hub.State{}, "192.0.2.2", "2001:db8::1"},
	} {
		if v4, v6 := adminIPs(s, tc.state); v4 != tc.v4 || v6 != tc.v6 {
			t.Errorf("%s: got %q / %q, want %q / %q", tc.name, v4, v6, tc.v4, tc.v6)
		}
	}
}
