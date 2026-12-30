package config

import (
	"net"
	"sort"
)

// PublicAddresses returns the public IP addresses on this server's network
// interfaces, for telling someone where DNS or SSH should point. IPv4 comes
// first, because not every network can reach an IPv6 address. Behind a
// provider's NAT the server does not know its public address, and the list
// is empty.
func PublicAddresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok {
			ips = append(ips, ipnet.IP)
		}
	}
	return public(ips)
}

func public(ips []net.IP) []string {
	var v4, v6 []string
	for _, ip := range ips {
		switch {
		case !ip.IsGlobalUnicast() || ip.IsPrivate():
		case ip.To4() != nil:
			v4 = append(v4, ip.String())
		default:
			v6 = append(v6, ip.String())
		}
	}
	sort.Strings(v4)
	sort.Strings(v6)
	return append(v4, v6...)
}
