package gateway

import (
	"bytes"
	"net"
	"slices"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"

	"github.com/nite-coder/bifrost/pkg/config"
)

var unixPeerTrustIP = net.ParseIP("127.0.0.1")

type clientIPResolver func(peerNetwork, peerAddr string, header *protocol.RequestHeader) string

func clientIPResolverFromOptions(serverOptions config.ServerOptions) (clientIPResolver, error) {
	headerNames := []string{"X-Forwarded-For", "X-Real-IP"}
	if len(serverOptions.RemoteIPHeaders) > 0 {
		headerNames = serverOptions.RemoteIPHeaders
	}
	trustedCIDRs := defaultTrustedCIDRs
	if len(serverOptions.TrustedCIDRS) > 0 {
		trustedCIDRs = make([]*net.IPNet, len(serverOptions.TrustedCIDRS))
		for i, cidr := range serverOptions.TrustedCIDRS {
			var err error
			_, trustedCIDRs[i], err = net.ParseCIDR(cidr)
			if err != nil {
				return nil, err
			}
		}
	}
	return newClientIPResolver(headerNames, trustedCIDRs), nil
}

func newClientIPResolver(headerNames []string, trustedCIDRs []*net.IPNet) clientIPResolver {
	return func(peerNetwork, peerAddr string, header *protocol.RequestHeader) string {
		peer, peerIP := parsePeer(peerNetwork, peerAddr)
		if !containsIP(trustedCIDRs, peerIP) {
			return peer
		}
		for _, headerName := range headerNames {
			if ip := forwardedClientIP(header.PeekAll(headerName), trustedCIDRs); ip != nil {
				return ip.String()
			}
		}
		return peer
	}
}

func (resolve clientIPResolver) fromConnection(c *app.RequestContext) string {
	addr := c.RemoteAddr()
	return resolve(addr.Network(), addr.String(), &c.Request.Header)
}

func parsePeer(network, addr string) (peer string, trustCheckIP net.IP) {
	if strings.HasPrefix(network, "unix") {
		return addr, unixPeerTrustIP
	}
	host, _, err := net.SplitHostPort(addr)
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
