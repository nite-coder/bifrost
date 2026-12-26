package compression

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/middleware/cors"
	httpproxy "github.com/nite-coder/bifrost/pkg/proxy/http"
	"github.com/nite-coder/bifrost/pkg/target"
)

func TestProxiedJSON(t *testing.T) {
	for _, size := range []int{4096, 200_000} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			want := jsonBody(size)
			gateway := startGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", strconv.Itoa(size))
				w.Header()["ETag"] = []string{`"v1"`}
				_, _ = w.Write(want)
			}, newHandler(t, nil))

			for _, encoding := range []string{"br", "gzip"} {
				resp := get(t, "http://"+gateway, map[string]string{"Accept-Encoding": encoding})
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)

				require.NoError(t, err)
				assert.Equal(t, encoding, resp.Header.Get("Content-Encoding"))
				assert.Equal(t, int64(len(body)), resp.ContentLength)
				assert.Equal(t, []string{`W/"v1"`}, resp.Header.Values("ETag"))
				assert.JSONEq(t, string(want), string(decode(t, encoding, body)))
			}
		})
	}
}

func TestProxiedStreamIsNotHeldBack(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		t.Run(contentType, func(t *testing.T) {
			const first, second = "data: first\n\n", "data: second\n\n"
			released := make(chan struct{})
			release := sync.OnceFunc(func() { close(released) })
			gateway := startGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", contentType)
				_, _ = io.WriteString(w, first)
				_ = http.NewResponseController(w).Flush()
				<-released
				_, _ = io.WriteString(w, second)
			}, newHandler(t, nil))
			t.Cleanup(release)

			resp := get(t, "http://"+gateway, map[string]string{"Accept-Encoding": "br, gzip"})
			defer resp.Body.Close()
			chunk := make([]byte, len(first))
			_, err := io.ReadFull(resp.Body, chunk)
			require.NoError(t, err)
			assert.Equal(t, first, string(chunk))
			assert.Empty(t, resp.Header.Get("Content-Encoding"))

			release()
			rest, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, second, string(rest))
		})
	}
}

func TestProxiedTruncatedBodyIsNotReportedAsComplete(t *testing.T) {
	gateway := startGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "200000")
		_, _ = w.Write(jsonBody(100_000))
	}, newHandler(t, nil))

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+gateway, nil)
	require.NoError(t, err)
	req.Header.Set("Accept-Encoding", "br, gzip")
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	if err == nil {
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
	}
	assert.Error(t, err)
}

func TestProxiedWebSocket(t *testing.T) {
	upgrader := websocket.Upgrader{}
	gateway := startGateway(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			kind, message, err := conn.ReadMessage()
			if err != nil {
				return
			}
			_ = conn.WriteMessage(kind, message)
		}
	}, newHandler(t, nil))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.DefaultDialer.DialContext(
		ctx,
		"ws://"+gateway,
		http.Header{"Accept-Encoding": {"br, gzip"}},
	)
	require.NoError(t, err)
	defer conn.Close()
	defer resp.Body.Close()
	assert.Empty(t, resp.Header.Get("Content-Encoding"))

	want := strings.Repeat("hello", 1000)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(want)))
	_, got, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, want, string(got))
}

func TestVaryWithCORS(t *testing.T) {
	const origin = "https://www.example.com"
	corsHandler := cors.NewMiddleware(cors.Config{AllowOrigins: []string{origin}, AllowMethods: []string{"GET"}})
	compressionHandler := newHandler(t, nil)

	tests := []struct {
		name        string
		middlewares []app.HandlerFunc
	}{
		{name: "compression outside CORS", middlewares: []app.HandlerFunc{compressionHandler, corsHandler}},
		{name: "CORS outside compression", middlewares: []app.HandlerFunc{corsHandler, compressionHandler}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := startGateway(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", "4096")
				_, _ = w.Write(jsonBody(4096))
			}, tt.middlewares...)

			resp := get(t, "http://"+gateway, map[string]string{"Accept-Encoding": "br", "Origin": origin})
			defer resp.Body.Close()

			assert.Equal(t, "br", resp.Header.Get("Content-Encoding"))
			assert.ElementsMatch(t, []string{"Origin", "Accept-Encoding"}, resp.Header.Values("Vary"))
		})
	}
}

func startGateway(t *testing.T, upstreamHandler http.HandlerFunc, middlewares ...app.HandlerFunc) string {
	t.Helper()
	upstream := httptest.NewServer(upstreamHandler)
	t.Cleanup(upstream.Close)

	proxy, err := httpproxy.New(httpproxy.Options{
		Target:   upstream.URL,
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: strings.TrimPrefix(upstream.URL, "http://"),
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}, nil)
	require.NoError(t, err)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gateway := server.New(
		server.WithListener(listener),
		server.WithStreamBody(true),
		server.WithDisablePrintRoute(true),
	)
	gateway.Use(middlewares...)
	gateway.Any("/", proxy.ServeHTTP)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = gateway.Run()
	}()
	t.Cleanup(func() {
		_ = gateway.Close()
		<-stopped
	})
	return listener.Addr().String()
}

func get(t *testing.T, url string, headers map[string]string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(req)
	require.NoError(t, err)
	return resp
}
