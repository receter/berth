package config

import (
	"net"
	"reflect"
	"testing"
)

func TestPublicAddressesPutIPv4First(t *testing.T) {
	var ips []net.IP
	for _, s := range []string{"127.0.0.1", "10.19.0.5", "2a03:b0c0:3:d0::1", "fe80::1", "46.101.20.30", "172.17.0.1", "::1", "157.230.1.2"} {
		ips = append(ips, net.ParseIP(s))
	}
	want := []string{"157.230.1.2", "46.101.20.30", "2a03:b0c0:3:d0::1"}
	if got := public(ips); !reflect.DeepEqual(got, want) {
		t.Errorf("public = %q, want %q", got, want)
	}
}
