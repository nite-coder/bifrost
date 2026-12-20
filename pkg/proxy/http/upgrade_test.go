package http

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/test/mock"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/log"
	"github.com/nite-coder/bifrost/pkg/target"
)

func TestProxy_UpgradeErrorPaths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		backendResp    string
		brokenClient   bool
		wantNoRawBytes bool
	}{
		{
			name:           "unexpected status",
			backendResp:    "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n",
			wantNoRawBytes: true,
		},
		{
			name: "non-printable upgrade protocol",
			backendResp: "HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\n" +
				"Upgrade: bad\x01proto\r\n\r\n",
			wantNoRawBytes: true,
		},
		{
			name: "mismatched upgrade protocol",
			backendResp: "HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\n" +
				"Upgrade: h2c\r\n\r\n",
			wantNoRawBytes: true,
		},
		{
			name: "client flush failure",
			backendResp: "HTTP/1.1 101 Switching Protocols\r\n" +
				"Connection: Upgrade\r\n" +
				"Upgrade: websocket\r\n\r\n",
			brokenClient: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })

			backendCloseCh := make(chan error, 1)
			go func() {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					backendCloseCh <- acceptErr
					return
				}
				defer conn.Close()

				_, _ = http.ReadRequest(bufio.NewReader(conn))
				_, _ = conn.Write([]byte(tt.backendResp))

				// Wait for the proxy to close its side of the backend connection.
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				var one [1]byte
				_, readErr := conn.Read(one[:])
				backendCloseCh <- readErr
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

			var logBuf bytes.Buffer
			ctx := log.NewContext(context.Background(), slog.New(slog.NewTextHandler(&logBuf, nil)))

			c := app.NewContext(0)
			c.Request.SetMethod(http.MethodGet)
			c.Request.SetRequestURI("/ws")
			c.Request.Header.Set("Connection", "Upgrade")
			c.Request.Header.Set("Upgrade", "websocket")

			var recorder *mock.Conn
			var clientConn network.Conn
			if tt.brokenClient {
				bc := mock.NewBrokenConn("")
				recorder = bc.Conn
				clientConn = bc
			} else {
				recorder = mock.NewConn("")
				clientConn = recorder
			}
			c.SetConn(clientConn)

			proxy.ServeHTTP(ctx, c)

			assert.Equal(t, http.StatusBadGateway, c.Response.StatusCode())
			assert.Empty(t, c.Response.Body())
			if tt.wantNoRawBytes {
				assert.Equal(t, 0, recorder.WriterRecorder().WroteLen())
			}
			assert.Equal(t, 1, strings.Count(logBuf.String(), "level=ERROR"), "logs:\n%s", logBuf.String())

			select {
			case closeErr := <-backendCloseCh:
				require.ErrorIs(t, closeErr, io.EOF, "backend connection must be closed by proxy")
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for backend connection to close")
			}
		})
	}
}
