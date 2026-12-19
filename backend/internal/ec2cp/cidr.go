package ec2cp

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

var (
	vpceServiceRe = regexp.MustCompile(`^com\.amazonaws\.[a-z0-9-]+\.[a-z0-9-]+(?:\.[a-z0-9-]+)*$`)
	safeIDRe      = regexp.MustCompile(`^[a-z0-9-]+$`)
)

func ValidateCIDR(cidr string) error {
	if _, err := netip.ParsePrefix(cidr); err != nil {
		return fmt.Errorf("invalid CIDR %q: %w", cidr, err)
	}
	return nil
}

func ValidateProtocol(proto string) error {
	switch strings.ToLower(proto) {
	case "-1", "1", "6", "17", "tcp", "udp", "icmp", "all":
		return nil
	default:
		return fmt.Errorf("invalid protocol %q", proto)
	}
}

func ValidatePort(port int) error {
	if port < -1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	return nil
}

func ValidateVPCEServiceName(name string) error {
	if !vpceServiceRe.MatchString(name) {
		return fmt.Errorf("invalid VPC endpoint service name %q", name)
	}
	return nil
}

func ValidateSafeID(id string) error {
	if !safeIDRe.MatchString(id) {
		return fmt.Errorf("invalid resource identifier %q", id)
	}
	return nil
}

func allocatePublicIP(used map[string]bool, prefix string) string {
	for i := 10; i < 250; i++ {
		cand := fmt.Sprintf("%s.%d", prefix, i)
		if !used[cand] {
			return cand
		}
	}
	return ""
}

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

// AllocateNextIP allocates the next free host IP starting at offset .10,
// skipping the highest usable host IP (broadcast - 1) reserved for Docker's bridge gateway.
func AllocateNextIP(cidr string, used map[string]bool) (string, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return "", fmt.Errorf("invalid IPv4 CIDR: %s", cidr)
	}
	masked := p.Masked().Addr().As4()
	bridgeGW := ""
	if p.Bits() >= 1 && p.Bits() <= 30 {
		hostBits := uint32(32 - p.Bits())
		base := uint32(masked[0])<<24 | uint32(masked[1])<<16 | uint32(masked[2])<<8 | uint32(masked[3])
		gw := base | ((uint32(1) << hostBits) - 2)
		bridgeGW = netip.AddrFrom4([4]byte{byte(gw >> 24), byte(gw >> 16), byte(gw >> 8), byte(gw)}).String()
	}
	addr := netip.AddrFrom4([4]byte{masked[0], masked[1], masked[2], masked[3] + 10})
	for i := 0; i < 240; i++ {
		if !p.Contains(addr) {
			break
		}
		s := addr.String()
		if s != bridgeGW && !used[s] {
			return s, nil
		}
		addr = addr.Next()
	}
	return "", fmt.Errorf("subnet %s exhausted", cidr)
}
