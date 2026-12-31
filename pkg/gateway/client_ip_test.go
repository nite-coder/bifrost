package gateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer"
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
		overIPv6        bool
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
			name:         "X-Forwarded-For is read before X-Real-IP by the default header list",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Real-IP: 198.51.100.2", "X-Forwarded-For: 198.51.100.1"},
			want:         "198.51.100.1",
		},
		{
			name:            "the second configured header is read when the first is absent",
			remoteIPHeaders: []string{"X-Real-IP", "X-Forwarded-For"},
			trustedCIDRs:    behindBalancer,
			headerLines:     []string{"X-Forwarded-For: 198.51.100.1"},
			want:            "198.51.100.1",
		},
		{
			name:         "a trailing comma is an entry that is not an address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 198.51.100.1,"},
			want:         "127.0.0.1",
		},
		{
			name:         "a leading comma is not reached once the client is found",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: ,198.51.100.1"},
			want:         "198.51.100.1",
		},
		{
			name:         "a leading comma stops the search before the leftmost address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: ,10.0.0.5"},
			want:         "127.0.0.1",
		},
		{
			name:         "an empty last line is an entry that is not an address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 198.51.100.1", "X-Forwarded-For: "},
			want:         "127.0.0.1",
		},
		{
			name:         "an IPv4 address with a port is not an address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 198.51.100.1:5000"},
			want:         "127.0.0.1",
		},
		{
			name:         "an IPv6 address in brackets is not an address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: [2001:db8::1]"},
			want:         "127.0.0.1",
		},
		{
			name:         "an IPv6 address in brackets with a port is not an address",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: [2001:db8::1]:443"},
			want:         "127.0.0.1",
		},
		{
			name:         "tabs around an entry are ignored",
			trustedCIDRs: behindBalancer,
			headerLines:  []string{"X-Forwarded-For: 198.51.100.1\t,\t10.0.0.5"},
			want:         "198.51.100.1",
		},
		{
			name:         "a trusted peer without any header",
			trustedCIDRs: behindBalancer,
			want:         "127.0.0.1",
		},
		{
			name:            "without trusted_cidrs an IPv6 peer is trusted",
			remoteIPHeaders: forwardedForOnly,
			overIPv6:        true,
			headerLines:     []string{"X-Forwarded-For: 2001:db8::1"},
			want:            "2001:db8::1",
		},
		{
			name:         "a trusted IPv6 peer",
			trustedCIDRs: []string{"::1/128"},
			overIPv6:     true,
			headerLines:  []string{"X-Forwarded-For: 2001:db8::1"},
			want:         "2001:db8::1",
		},
		{
			name:         "an untrusted IPv6 peer",
			trustedCIDRs: behindBalancer,
			overIPv6:     true,
			headerLines:  []string{"X-Forwarded-For: 2001:db8::1"},
			want:         "::1",
		},
		{
			name:        "without either setting only the first line is read",
			headerLines: []string{"X-Forwarded-For: 198.51.100.1", "X-Forwarded-For: 203.0.113.9"},
			want:        "198.51.100.1",
		},
		{
			name:        "without either setting the hertz default stays",
			headerLines: []string{"X-Forwarded-For: ::ffff:203.0.113.9"},
			want:        "::ffff:203.0.113.9",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := "127.0.0.1"
			if tt.overIPv6 {
				requireLoopback(t, "::1")
				host = "::1"
			}
			serverOptions := config.ServerOptions{
				Bind:            net.JoinHostPort(host, "0"),
				RemoteIPHeaders: tt.remoteIPHeaders,
				TrustedCIDRS:    tt.trustedCIDRs,
			}

			t.Run("h1", func(t *testing.T) {
				address := startClientIPServer(t, serverOptions)

				assert.Equal(t, tt.want, requestClientIP(t, address, tt.headerLines))
			})
			t.Run("h2", func(t *testing.T) {
				options := serverOptions
				options.HTTP2 = true
				address := startClientIPServer(t, options)

				got, _ := requestClientIPOverH2C(t, newH2CClient(t, host), address, tt.headerLines...)

				assert.Equal(t, tt.want, got)
			})
		})
	}
}

func requireLoopback(t *testing.T, ip string) {
	t.Helper()

	probe, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		t.Skipf("loopback address %s is not available: %v", ip, err)
	}
	require.NoError(t, probe.Close())
}

func TestServerClientIP_HTTP2RequestsOnOneConnection(t *testing.T) {
	address := startClientIPServer(t, config.ServerOptions{
		Bind:         "127.0.0.1:0",
		HTTP2:        true,
		TrustedCIDRS: []string{loopbackProxy},
	})
	client := newH2CClient(t, "127.0.0.1")

	first, _ := requestClientIPOverH2C(t, client, address, "X-Forwarded-For: 198.51.100.1")
	second, reused := requestClientIPOverH2C(t, client, address, "X-Forwarded-For: 198.51.100.2")
	third, _ := requestClientIPOverH2C(t, client, address)

	require.True(t, reused)
	assert.Equal(t, "198.51.100.1", first)
	assert.Equal(t, "198.51.100.2", second)
	assert.Equal(t, "127.0.0.1", third)
}

func TestServerClientIP_HTTP2PeersDoNotShareAnAnswer(t *testing.T) {
	requireLoopback(t, "127.0.0.2")
	address := startClientIPServer(t, config.ServerOptions{
		Bind:         "127.0.0.1:0",
		HTTP2:        true,
		TrustedCIDRS: []string{loopbackProxy},
	})
	trusted := newH2CClient(t, "127.0.0.1")
	untrusted := newH2CClient(t, "127.0.0.2")

	for range 20 {
		fromTrusted, _ := requestClientIPOverH2C(t, trusted, address, "X-Forwarded-For: 198.51.100.1")
		fromUntrusted, _ := requestClientIPOverH2C(t, untrusted, address, "X-Forwarded-For: 198.51.100.1")

		require.Equal(t, "198.51.100.1", fromTrusted)
		require.Equal(t, "127.0.0.2", fromUntrusted)
	}
}

type clientIPTracer struct {
	atStart  chan string
	atFinish chan string
}

func (tr clientIPTracer) Start(ctx context.Context, c *app.RequestContext) context.Context {
	tr.atStart <- c.ClientIP()
	return ctx
}

func (tr clientIPTracer) Finish(_ context.Context, c *app.RequestContext) {
	tr.atFinish <- c.ClientIP()
}

func TestServerClientIP_HTTP2TracersSeeTheClientAroundProxying(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(upstream.Close)
	tr := clientIPTracer{atStart: make(chan string, 1), atFinish: make(chan string, 1)}
	address := startProxyingServer(t, upstream.URL, config.ServerOptions{
		Bind:         "127.0.0.1:0",
		HTTP2:        true,
		TrustedCIDRS: []string{loopbackProxy},
	}, tr)

	requestClientIPOverH2C(t, newH2CClient(t, "127.0.0.1"), address,
		"X-Forwarded-For: 203.0.113.9", "X-Forwarded-For: 198.51.100.1")

	assert.Equal(t, "198.51.100.1", <-tr.atStart)
	assert.Equal(t, "198.51.100.1", <-tr.atFinish)
}

func TestServerClientIP_UpstreamIsToldThePeerNotTheClient(t *testing.T) {
	received := make(chan []string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- r.Header.Values("X-Forwarded-For")
	}))
	t.Cleanup(upstream.Close)
	address := startProxyingServer(t, upstream.URL, config.ServerOptions{
		Bind:         "127.0.0.1:0",
		TrustedCIDRS: []string{loopbackProxy},
	})

	requestClientIP(t, address, []string{"X-Forwarded-For: 198.51.100.1"})

	assert.Equal(t, []string{"198.51.100.1, 127.0.0.1"}, <-received)
}

func newH2CClient(t *testing.T, localIP string) *http.Client {
	t.Helper()

	protocols := &http.Protocols{}
	protocols.SetUnencryptedHTTP2(true)
	dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(localIP)}}
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{Protocols: protocols, DialContext: dialer.DialContext},
	}
	t.Cleanup(client.CloseIdleConnections)

	return client
}

func requestClientIPOverH2C(
	t *testing.T,
	client *http.Client,
	address string,
	headerLines ...string,
) (body string, reusedConnection bool) {
	t.Helper()

	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reusedConnection = info.Reused },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/", nil)
	require.NoError(t, err)
	for _, line := range headerLines {
		name, value, _ := strings.Cut(line, ":")
		req.Header.Add(name, strings.TrimPrefix(value, " "))
	}

	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, "HTTP/2.0", resp.Proto)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	content, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return string(content), reusedConnection
}

func TestNewHTTPServer_InvalidTrustedCIDR(t *testing.T) {
	options := config.NewOptions()
	options.SkipResolver = true
	bifrost, err := NewBifrost(options, ModeNormal)
	require.NoError(t, err)
	t.Cleanup(func() { _ = bifrost.ShutdownNow(context.Background()) })

	_, err = newHTTPServer(bifrost, config.ServerOptions{
		ID:           "client_ip",
		TrustedCIDRS: []string{"10.0.0.0"},
	}, nil, ListenerDisabled)

	assert.Error(t, err)
}

type unixPeerConn struct {
	network.Conn
}

func (unixPeerConn) RemoteAddr() net.Addr {
	return &net.UnixAddr{Name: "@client", Net: "unix"}
}

func TestClientIPResolver_UnixPeer(t *testing.T) {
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

			got := newClientIPResolver([]string{"X-Forwarded-For"}, []*net.IPNet{trusted}).fromConnection(c)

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

	return serveClientIP(t, bifrost, serverOptions)
}

func startProxyingServer(
	t *testing.T,
	upstreamURL string,
	serverOptions config.ServerOptions,
	tracers ...tracer.Tracer,
) string {
	t.Helper()

	options := config.NewOptions()
	options.SkipResolver = true
	options.Services["upstream"] = config.ServiceOptions{URL: upstreamURL}
	route := &config.RouteOptions{ID: "all", Paths: []string{"/"}, ServiceID: "upstream"}
	options.Routes = append(options.Routes, route)
	bifrost, err := NewBifrost(options, ModeNormal)
	require.NoError(t, err)
	serverOptions.ID = "client_ip"

	return serveClientIP(t, bifrost, serverOptions, tracers...)
}

func serveClientIP(
	t *testing.T,
	bifrost *Bifrost,
	serverOptions config.ServerOptions,
	tracers ...tracer.Tracer,
) string {
	t.Helper()

	httpServer, err := newHTTPServer(bifrost, serverOptions, tracers, ListenerEnabled)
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
