package config

import (
	"net"
	"sort"
)

// PublicAddresses returns the public IP addresses on this server's network
// interfaces, for telling someone where DNS or SSH should point. Behind a
// provider's NAT the server does not know its public address, and the list
// is empty.
func PublicAddresses() []string {
	var public []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.IsGlobalUnicast() && !ipnet.IP.IsPrivate() {
			public = append(public, ipnet.IP.String())
		}
	}
	sort.Strings(public)
	return public
}
