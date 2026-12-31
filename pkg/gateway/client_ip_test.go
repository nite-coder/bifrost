package gateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
)

const loopbackProxy = "127.0.0.1/32"

func TestServerClientIP(t *testing.T) {
	behindBalancer := []string{loopbackProxy, "10.0.0.0/8"}
	forwardedForOnly := []string{"X-Forwarded-For"}

	tests := []struct {
		name            string
		remoteIPHeaders []string
		trustedCIDRs    []string
		headerLines     []string
		want            string
	}{
		{
			name:         "a line sent by the user does not override the line of the balancer",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 203.0.113.9",
				"X-Forwarded-For: 198.51.100.1, 10.0.0.5",
			},
			want: "198.51.100.1",
		},
		{
			name:         "one combined line",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 203.0.113.9, 198.51.100.1, 10.0.0.5"},
			want:         "198.51.100.1",
		},
		{
			name:         "three lines",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 203.0.113.9",
				"X-Forwarded-For: 198.51.100.1",
				"X-Forwarded-For: 10.0.0.5",
			},
			want: "198.51.100.1",
		},
		{
			name:         "header name in lower case",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"x-forwarded-for: 203.0.113.9",
				"X-FORWARDED-FOR: 198.51.100.1",
			},
			want: "198.51.100.1",
		},
		{
			name:            "X-Real-IP is ignored when only X-Forwarded-For is configured",
			remoteIPHeaders: forwardedForOnly,
			trustedCIDRs:    behindBalancer,
			headerLines:     []string{"X-Real-IP: 203.0.113.9"},
			want:            "127.0.0.1",
		},
		{
			name:         "X-Real-IP is read by the default header list",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Real-IP: 203.0.113.9"},
			want:         "203.0.113.9",
		},
		{
			name:            "headers are read in the configured order",
			remoteIPHeaders: []string{"X-Real-IP", "X-Forwarded-For"},
			trustedCIDRs:    behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 198.51.100.1",
				"X-Real-IP: 198.51.100.2",
			},
			want: "198.51.100.2",
		},
		{
			name:         "every address trusted takes the leftmost of all lines",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 10.0.0.7",
				"X-Forwarded-For: 10.0.0.5",
			},
			want: "10.0.0.7",
		},
		{
			name:            "without trusted_cidrs every address is trusted",
			remoteIPHeaders: forwardedForOnly,
			headerLines: []string{
				"X-Forwarded-For: 203.0.113.9",
				"X-Forwarded-For: 198.51.100.1",
			},
			want: "203.0.113.9",
		},
		{
			name:         "an entry that is not an address stops the search",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 198.51.100.1",
				"X-Forwarded-For: unknown, 10.0.0.5",
			},
			want: "127.0.0.1",
		},
		{
			name:         "an entry that is not an address moves on to the next header",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: 198.51.100.1, unknown",
				"X-Real-IP: 198.51.100.2",
			},
			want: "198.51.100.2",
		},
		{
			name:         "an empty header moves on to the next header",
			trustedCIDRs: behindBalancer,
			headerLines: []string{
				"X-Forwarded-For: ",
				"X-Real-IP: 198.51.100.2",
			},
			want: "198.51.100.2",
		},
		{
			name:         "an empty header alone",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: "},
			want:         "127.0.0.1",
		},
		{
			name:         "an untrusted peer is not asked for headers",
			trustedCIDRs: []string{"10.0.0.0/8"},
			headerLines: []string{
				"X-Forwarded-For: 203.0.113.9",
				"X-Real-IP: 203.0.113.9",
			},
			want: "127.0.0.1",
		},
		{
			name:         "IPv6 is returned in its shortest form",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 2001:DB8:0:0:0:0:0:1"},
			want:         "2001:db8::1",
		},
		{
			name:         "an IPv4-mapped client is returned as IPv4",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: ::ffff:203.0.113.9"},
			want:         "203.0.113.9",
		},
		{
			name:         "an IPv4-mapped proxy matches an IPv4 range",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 198.51.100.1, ::ffff:10.0.0.5"},
			want:         "198.51.100.1",
		},
		{
			name:        "without either setting the hertz default stays",
			headerLines: []string{"X-Forwarded-For: ::ffff:203.0.113.9"},
			want:        "::ffff:203.0.113.9",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			address := startClientIPServer(t, config.ServerOptions{
				Bind:            "127.0.0.1:0",
				RemoteIPHeaders: tt.remoteIPHeaders,
				TrustedCIDRS:    tt.trustedCIDRs,
			})

			assert.Equal(t, tt.want, requestClientIP(t, address, tt.headerLines))
		})
	}
}

func TestServerClientIP_IPv6Peer(t *testing.T) {
	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback is not available: %v", err)
	}
	require.NoError(t, probe.Close())

	tests := []struct {
		name         string
		trustedCIDRs []string
		want         string
	}{
		{name: "trusted", trustedCIDRs: []string{"::1/128"}, want: "2001:db8::1"},
		{name: "untrusted", trustedCIDRs: []string{loopbackProxy}, want: "::1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			address := startClientIPServer(t, config.ServerOptions{Bind: "[::1]:0", TrustedCIDRS: tt.trustedCIDRs})

			assert.Equal(t, tt.want, requestClientIP(t, address, []string{"X-Forwarded-For: 2001:db8::1"}))
		})
	}
}

type unixPeerConn struct {
	network.Conn
}

func (unixPeerConn) RemoteAddr() net.Addr {
	return &net.UnixAddr{Name: "@client", Net: "unix"}
}

func TestClientIPFunc_UnixPeer(t *testing.T) {
	tests := []struct {
		name        string
		trustedCIDR string
		headerValue string
		want        string
	}{
		{name: "trusted as loopback", trustedCIDR: loopbackProxy, headerValue: "198.51.100.1", want: "198.51.100.1"},
		{name: "trusted without an address in the header", trustedCIDR: loopbackProxy, want: "@client"},
		{name: "untrusted", trustedCIDR: "10.0.0.0/8", headerValue: "198.51.100.1", want: "@client"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, trusted, err := net.ParseCIDR(tt.trustedCIDR)
			require.NoError(t, err)
			c := app.NewContext(0)
			c.SetConn(unixPeerConn{})
			if tt.headerValue != "" {
				c.Request.Header.Add("X-Forwarded-For", tt.headerValue)
			}

			got := newClientIPFunc([]string{"X-Forwarded-For"}, []*net.IPNet{trusted})(c)

			assert.Equal(t, tt.want, got)
		})
	}
}

func startClientIPServer(t *testing.T, serverOptions config.ServerOptions) string {
	t.Helper()

	options := config.NewOptions()
	options.SkipResolver = true
	bifrost, err := NewBifrost(options, ModeNormal)
	require.NoError(t, err)
	bifrost.middlewares["echo_client_ip"] = func(_ context.Context, c *app.RequestContext) {
		c.String(http.StatusOK, c.ClientIP())
		c.Abort()
	}
	serverOptions.ID = "client_ip"
	serverOptions.Middlewares = []config.MiddlwareOptions{{Use: "echo_client_ip"}}

	httpServer, err := newHTTPServer(bifrost, serverOptions, nil, ListenerEnabled)
	require.NoError(t, err)
	go httpServer.Run()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
		_ = bifrost.ShutdownNow(ctx)
	})

	return httpServer.listener.Addr().String()
}

func requestClientIP(t *testing.T, address string, headerLines []string) string {
	t.Helper()

	conn, err := net.Dial("tcp", address)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(30*time.Second)))

	lines := append([]string{"GET / HTTP/1.1", "Host: example.com", "Connection: close"}, headerLines...)
	_, err = io.WriteString(conn, strings.Join(lines, "\r\n")+"\r\n\r\n")
	require.NoError(t, err)

	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return string(body)
}
