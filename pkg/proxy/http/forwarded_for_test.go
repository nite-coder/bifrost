package http

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/target"
)

func TestProxy_ForwardedForSentUpstream(t *testing.T) {
	received := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- fmt.Sprintf("%q", r.Header.Values("X-Forwarded-For"))
	}))
	t.Cleanup(upstream.Close)
	address := startForwardingProxy(t, upstream)

	tests := []struct {
		name        string
		headerLines []string
		want        string
	}{
		{name: "no header", want: `["127.0.0.1"]`},
		{name: "one address", headerLines: []string{"X-Forwarded-For: a"}, want: `["a, 127.0.0.1"]`},
		{name: "one list", headerLines: []string{"X-Forwarded-For: a, b"}, want: `["a, b, 127.0.0.1"]`},
		{name: "one empty header stays as it is", headerLines: []string{"X-Forwarded-For: "}, want: `[""]`},
		{
			name:        "two lines become one with the peer last",
			headerLines: []string{"X-Forwarded-For: a", "X-Forwarded-For: b"},
			want:        `["a, b, 127.0.0.1"]`,
		},
		{
			name:        "three lines keep their order",
			headerLines: []string{"X-Forwarded-For: a", "x-forwarded-for: b, c", "X-FORWARDED-FOR: d"},
			want:        `["a, b, c, d, 127.0.0.1"]`,
		},
		{
			name:        "an empty line among others keeps its place",
			headerLines: []string{"X-Forwarded-For: ", "X-Forwarded-For: a"},
			want:        `[", a, 127.0.0.1"]`,
		},
		{
			name:        "two empty lines keep both places",
			headerLines: []string{"X-Forwarded-For: ", "X-Forwarded-For: "},
			want:        `[", , 127.0.0.1"]`,
		},
		{
			name:        "an empty last line keeps its place",
			headerLines: []string{"X-Forwarded-For: a", "X-Forwarded-For: "},
			want:        `["a, , 127.0.0.1"]`,
		},
		{
			name: "a Connection header does not remove it",
			headerLines: []string{
				"Connection: X-Forwarded-For",
				"X-Forwarded-For: a, b",
			},
			want: `["a, b, 127.0.0.1"]`,
		},
		{
			name: "a Connection header naming it among others in another case does not remove it",
			headerLines: []string{
				"Connection: close, x-FORWARDED-for ,X-Extra",
				"X-Forwarded-For: a",
				"X-Forwarded-For: b",
			},
			want: `["a, b, 127.0.0.1"]`,
		},
		{
			name: "a protocol upgrade is forwarded the same way",
			headerLines: []string{
				"Connection: Upgrade",
				"Upgrade: websocket",
				"X-Forwarded-For: a",
				"X-Forwarded-For: b",
			},
			want: `["a, b, 127.0.0.1"]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sendRawRequest(t, address, tt.headerLines)

			assert.Equal(t, tt.want, <-received)
		})
	}
}

func startForwardingProxy(t *testing.T, upstream *httptest.Server) string {
	t.Helper()

	proxy, err := New(Options{
		Target:   upstream.URL,
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: upstream.Listener.Addr().String(),
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}, nil)
	require.NoError(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	front := server.New(server.WithListener(listener))
	front.GET("/", proxy.ServeHTTP)
	go func() { _ = front.Run() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = front.Shutdown(ctx)
	})

	return listener.Addr().String()
}

func sendRawRequest(t *testing.T, address string, headerLines []string) {
	t.Helper()

	conn, err := net.Dial("tcp", address)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(30*time.Second)))

	lines := append([]string{"GET / HTTP/1.1", "Host: example.com"}, headerLines...)
	_, err = io.WriteString(conn, strings.Join(lines, "\r\n")+"\r\n\r\n")
	require.NoError(t, err)

	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
}
