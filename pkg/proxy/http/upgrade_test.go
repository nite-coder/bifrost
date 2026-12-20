package http

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/target"
)

func TestProxy_UpgradeInvalidResponseProtocol(t *testing.T) {
	t.Parallel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()

		_, _ = http.ReadRequest(bufio.NewReader(conn))
		_, _ = conn.Write([]byte(
			"HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\n" +
				"Upgrade: bad\x01proto\r\n\r\n",
		))
	}()

	targetURL := "http://" + ln.Addr().String()
	p, err := New(Options{
		Target:   targetURL,
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: targetURL,
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}, nil)
	require.NoError(t, err)

	proxy, ok := p.(*Proxy)
	require.True(t, ok)
	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("/ws")
	c.Request.Header.Set("Connection", "Upgrade")
	c.Request.Header.Set("Upgrade", "websocket")

	proxy.ServeHTTP(context.Background(), c)

	assert.Equal(t, http.StatusBadGateway, c.Response.StatusCode())
}
