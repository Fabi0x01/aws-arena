package ec2cp

import (
	"fmt"
	"net/netip"
)

// Overlaps reports whether two IPv4/IPv6 CIDR blocks share any address.
func Overlaps(cidrA, cidrB string) bool {
	a, err := netip.ParsePrefix(cidrA)
	if err != nil {
		return false
	}
	b, err := netip.ParsePrefix(cidrB)
	if err != nil {
		return false
	}
	return a.Overlaps(b)
}

// SubnetReservedIPs returns the deterministic VPC router (.1) and DNS (.2) addresses.
func SubnetReservedIPs(cidr string) (routerIP, dnsIP string, err error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return "", "", fmt.Errorf("invalid IPv4 CIDR: %s", cidr)
	}
	base := p.Masked().Addr().As4()
	base[3] += 1
	routerIP = netip.AddrFrom4(base).String()
	base[3] += 1
	dnsIP = netip.AddrFrom4(base).String()
	return routerIP, dnsIP, nil
}

// AllocateNextIP allocates the next free host IP starting at offset .10.
func AllocateNextIP(cidr string, used map[string]bool) (string, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return "", fmt.Errorf("invalid IPv4 CIDR: %s", cidr)
	}
	masked := p.Masked().Addr().As4()
	addr := netip.AddrFrom4([4]byte{masked[0], masked[1], masked[2], masked[3] + 10})
	for i := 0; i < 240; i++ {
		if !p.Contains(addr) {
			break
		}
		s := addr.String()
		if !used[s] {
			return s, nil
		}
		addr = addr.Next()
	}
	return "", fmt.Errorf("subnet %s exhausted", cidr)
}
