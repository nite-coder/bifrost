package gateway

import (
	"bytes"
	"net"
	"slices"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
)

var unixPeerTrustIP = net.ParseIP("127.0.0.1")

func newClientIPFunc(headerNames []string, trustedCIDRs []*net.IPNet) app.ClientIP {
	return func(c *app.RequestContext) string {
		peer, peerIP := peerAddress(c.RemoteAddr())
		if !containsIP(trustedCIDRs, peerIP) {
			return peer
		}
		for _, headerName := range headerNames {
			if ip := forwardedClientIP(c.Request.Header.PeekAll(headerName), trustedCIDRs); ip != nil {
				return ip.String()
			}
		}
		return peer
	}
}

func peerAddress(addr net.Addr) (peer string, trustCheckIP net.IP) {
	if strings.HasPrefix(addr.Network(), "unix") {
		return addr.String(), unixPeerTrustIP
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return "", nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return host, nil
	}
	return ip.String(), ip
}

func forwardedClientIP(headerLines [][]byte, trustedCIDRs []*net.IPNet) net.IP {
	hops := strings.Split(string(bytes.Join(headerLines, []byte(","))), ",")
	for i, hop := range slices.Backward(hops) {
		ip := net.ParseIP(strings.TrimSpace(hop))
		if ip == nil {
			return nil
		}
		isLeftmost := i == 0
		if isLeftmost || !containsIP(trustedCIDRs, ip) {
			return ip
		}
	}
	return nil
}

func containsIP(networks []*net.IPNet, ip net.IP) bool {
	return slices.ContainsFunc(networks, func(network *net.IPNet) bool {
		return network.Contains(ip)
	})
}
