package config

import (
	"errors"
	"net"
	"strings"
)

// ParseTrustedProxyCIDRs is shared by startup validation and the rate limiter.
// Errors intentionally omit the input address.
func ParseTrustedProxyCIDRs(entries []string) ([]*net.IPNet, error) {
	nets := make([]*net.IPNet, 0, len(entries))
	for _, entry := range entries {
		for _, raw := range strings.Split(entry, ",") {
			cidr := strings.TrimSpace(raw)
			if cidr == "" {
				continue
			}
			if ip := net.ParseIP(cidr); ip != nil {
				bits := 128
				if ip.To4() != nil {
					ip = ip.To4()
					bits = 32
				}
				nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
				continue
			}
			_, network, err := net.ParseCIDR(cidr)
			if err != nil {
				return nil, errors.New("invalid trusted proxy IP address or CIDR")
			}
			nets = append(nets, network)
		}
	}
	if len(nets) == 0 {
		return nil, errors.New("trusted proxy CIDR list is empty")
	}
	return nets, nil
}
