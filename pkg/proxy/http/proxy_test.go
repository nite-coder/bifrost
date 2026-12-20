package http

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/client"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol"
	gwebsocket "github.com/gorilla/websocket"
	"github.com/hertz-contrib/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.27.0"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/target"
)

// Reverse proxy tests.
const (
	fakeHopHeader       = "X-Fake-Hop-Header-For-Test"
	fakeConnectionToken = "X-Fake-Connection-Token" //nolint:gosec
)

func init() {
	hopHeaders = append(hopHeaders, fakeHopHeader)
	hopHeaders = append(hopHeaders, fakeConnectionToken)
}

func TestReverseProxy(t *testing.T) {
	const backendResponse = "I am the backend"
	const backendStatus = 404
	serv := server.New(
		server.WithHostPorts("127.0.0.1:9990"),
		server.WithExitWaitTime(1*time.Second),
	)

	// client request: /backend
	// updatream: /proxy/backend

	serv.GET("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		if ctx.Query("mode") == "hangup" {
			_ = ctx.GetConn().Close()
			return
		}
		if ctx.Request.Header.Get("X-Forwarded-For") == "" {
			t.Error("didn't get X-Forwarded-For header")
		}
		if c := ctx.Request.Header.Get("Connection"); c != "" {
			t.Errorf("handler got Connection header value %q", c)
		}

		if c := ctx.Request.Header.Get("Upgrade"); c != "" {
			t.Errorf("handler got Upgrade header value %q", c)
		}
		if c := ctx.Request.Header.Get("Proxy-Connection"); c != "" {
			t.Errorf("handler got Proxy-Connection header value %q", c)
		}

		if c := ctx.Request.Header.Get("Host"); c != "abc.com" {
			t.Errorf("handler got Host header value %q", c)
		}

		ctx.Response.Header.Set("Trailers", "not a special header field name")
		ctx.Response.Header.Set("Trailer", "X-Trailer")
		ctx.Response.Header.Set("X-Foo", "bar")
		ctx.Response.Header.Set("Upgrade", "foo")
		ctx.Response.Header.Set(fakeHopHeader, "foo")
		ctx.Response.Header.Add("X-Multi-Value", "foo")
		ctx.Response.Header.Add("X-Multi-Value", "bar")
		c := protocol.AcquireCookie()
		c.SetKey("flavor")
		c.SetValue("chocolateChip")
		ctx.Response.Header.SetCookie(c)
		protocol.ReleaseCookie(c)
		ctx.Response.Header.Set("X-Trailer", "trailer_value")
		ctx.Response.Header.Set(http.TrailerPrefix+"X-Unannounced-Trailer", "unannounced_trailer_value")
		ctx.Data(backendStatus, "application/json", []byte(backendResponse))
	})

	proxyOptions := Options{
		Target:           "http://127.0.0.1:9990/proxy",
		Protocol:         config.ProtocolHTTP,
		IsTracingEnabled: true,
		PassHostHeader:   true,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9990",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}

	proxy, err := New(proxyOptions, nil)
	if err != nil {
		t.Errorf("proxy error: %v", err)
	}

	serv.GET("/backend", func(c context.Context, ctx *app.RequestContext) {
		proxy.ServeHTTP(c, ctx)
	})
	go serv.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9990", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = serv.Shutdown(ctx)
	}()

	cli, _ := client.NewClient()
	req := protocol.AcquireRequest()
	res := protocol.AcquireResponse()
	req.Header.Set("Connection", "close, TE")
	req.Header.Add("Te", "foo")
	req.Header.Add("Te", "bar, trailers")
	req.Header.Set("Proxy-Connection", "should be deleted")
	req.Header.Set("Upgrade", "foo")
	req.SetConnectionClose()
	req.SetRequestURI("http://localhost:9990/backend")
	req.Header.Set("Host", "abc.com")

	_ = cli.Do(context.Background(), req, res)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if g, e := res.StatusCode(), backendStatus; g != e {
		t.Errorf("got res.StatusCode %d; expected %d", g, e)
	}
	if g, e := res.Header.Get("X-Foo"), "bar"; g != e {
		t.Errorf("got X-Foo %q; expected %q", g, e)
	}
	if c := res.Header.Get(fakeHopHeader); c != "" {
		t.Errorf("got %s header value %q", fakeHopHeader, c)
	}
	if g, e := res.Header.Get("Trailers"), "not a special header field name"; g != e {
		t.Errorf("header Trailers = %q; want %q", g, e)
	}
	length := 0
	res.Header.VisitAll(func(key, _ []byte) {
		if string(key) == "X-Multi-Value" {
			length++
		}
	})
	if length != 2 {
		t.Errorf("got %d X-Multi-Value header values; expected %d", 2, length)
	}
	length = 0
	res.Header.VisitAll(func(key, _ []byte) {
		if string(key) == "Set-Cookie" {
			length++
		}
	})
	if length != 1 {
		t.Fatalf("got %d SetCookies, want %d", 1, 0)
	}

	cookie := protocol.AcquireCookie()
	cookie.SetKey("flavor")
	if has := res.Header.Cookie(cookie); !has {
		t.Errorf("unexpected cookie %q", cookie)
	}
	if g, e := string(res.Body()), backendResponse; g != e {
		t.Errorf("got body %q; expected %q", g, e)
	}

	// Test that a backend failing to be reached or one which doesn't return
	// a response results in a StatusBadGateway.
	req.SetRequestURI("http://localhost:9990/backend?mode=hangup")
	_ = cli.Do(context.Background(), req, res)
	if res.StatusCode() != http.StatusBadGateway {
		t.Errorf("request to bad proxy = %v; want 502 StatusBadGateway", res.StatusCode())
	}
}

func TestReverseProxyStripHeadersPresentInConnection(t *testing.T) {
	hopHeaders = append(hopHeaders, fakeHopHeader)
	const backendResponse = "I am the backend"

	// someConnHeader is some arbitrary header to be declared as a hop-by-hop header
	// in the Request's Connection header.
	const someConnHeader = "X-Some-Conn-Header"
	r := server.New(
		server.WithHostPorts("127.0.0.1:9991"),
		server.WithExitWaitTime(1*time.Second),
	)

	r.GET("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		if c := ctx.Request.Header.Get("Connection"); c != "" {
			t.Errorf("handler got header %q = %q; want empty", "Connection", c)
		}
		if c := ctx.Request.Header.Get(fakeConnectionToken); c != "" {
			t.Errorf("handler got header %q = %q; want empty", fakeConnectionToken, c)
		}
		if c := ctx.Request.Header.Get(someConnHeader); c != "" {
			t.Errorf("handler got header %q = %q; want empty", someConnHeader, c)
		}
		ctx.Response.Header.Add("Connection", "Upgrade, "+fakeConnectionToken)
		ctx.Response.Header.Add("Connection", someConnHeader)
		ctx.Response.Header.Set(someConnHeader, "should be deleted")
		ctx.Response.Header.Set(fakeConnectionToken, "should be deleted")
		ctx.Data(200, "application/json", []byte(backendResponse))
	})

	proxyOptions := Options{
		Target:   "http://127.0.0.1:9991/proxy",
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9991",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	proxy, err := New(proxyOptions, nil)
	if err != nil {
		t.Errorf("proxy error: %v", err)
	}

	r.GET("/backend", func(cc context.Context, ctx *app.RequestContext) {
		proxy.ServeHTTP(cc, ctx)
	})
	go r.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9991", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()

	cli, _ := client.NewClient()
	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()
	req.Header.Set(someConnHeader, "should be deleted")
	req.Header.Add("Connection", "Upgrade, "+fakeConnectionToken)
	req.Header.Add("Connection", someConnHeader)
	req.Header.Set(fakeConnectionToken, "should be deleted")
	req.SetRequestURI("http://localhost:9991/backend")
	_ = cli.Do(context.Background(), req, resp)

	if got, want := string(resp.Body()), backendResponse; got != want {
		t.Errorf("got body %q; want %q", got, want)
	}
	if c := resp.Header.Get("Connection"); c != "" {
		t.Errorf("handler got header %q = %q; want empty", "Connection", c)
	}
	if c := resp.Header.Get(someConnHeader); c != "" {
		t.Errorf("handler got header %q = %q; want empty", someConnHeader, c)
	}
	if c := resp.Header.Get(fakeConnectionToken); c != "" {
		t.Errorf("handler got header %q = %q; want empty", fakeConnectionToken, c)
	}
}

func TestReverseProxyStripEmptyConnection(t *testing.T) {
	const backendResponse = "I am the backend"

	// someConnHeader is some arbitrary header to be declared as a hop-by-hop header
	// in the Request's Connection header.
	const someConnHeader = "X-Some-Conn-Header"
	r := server.New(
		server.WithHostPorts("127.0.0.1:9992"),
		server.WithExitWaitTime(1*time.Second),
	)

	r.GET("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		if c := ctx.Request.Header.Get("Connection"); c != "" {
			t.Errorf("handler got header %q = %v; want empty", "Connection", c)
		}
		if c := ctx.Request.Header.Get(someConnHeader); c != "" {
			t.Errorf("handler got header %q = %q; want empty", someConnHeader, c)
		}
		ctx.Response.Header.Add("Connection", "")
		ctx.Response.Header.Add("Connection", someConnHeader)
		ctx.Response.Header.Set(someConnHeader, "should be deleted")
		ctx.Data(200, "application/json", []byte(backendResponse))
	})

	proxyOptions := Options{
		Target:   "http://127.0.0.1:9992/proxy",
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9992",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	proxy, err := New(proxyOptions, nil)
	if err != nil {
		t.Errorf("proxy error: %v", err)
	}
	r.GET("/backend", func(cc context.Context, ctx *app.RequestContext) {
		proxy.ServeHTTP(cc, ctx)
	})
	go r.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9992", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()
	cli, _ := client.NewClient()
	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()

	req.Header.Add("Connection", "")
	req.Header.Add("Connection", someConnHeader)
	req.Header.Set(someConnHeader, "should be deleted")
	req.SetRequestURI("http://localhost:9992/backend")
	_ = cli.Do(context.Background(), req, resp)

	if got, want := string(resp.Body()), backendResponse; got != want {
		t.Errorf("got body %q; want %q", got, want)
	}
	if c := resp.Header.Get("Connection"); c != "" {
		t.Errorf("handler got header %q = %q; want empty", "Connection", c)
	}
	if c := resp.Header.Get(someConnHeader); c != "" {
		t.Errorf("handler got header %q = %q; want empty", someConnHeader, c)
	}
}

func TestXForwardedFor(t *testing.T) {
	const prevForwardedFor = "client ip"
	const backendResponse = "I am the backend"
	const backendStatus = 404
	r := server.New(
		server.WithHostPorts("127.0.0.1:9993"),
		server.WithExitWaitTime(1*time.Second),
	)

	r.GET("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		if ctx.Request.Header.Get("X-Forwarded-For") == "" {
			t.Error("didn't get X-Forwarded-For header")
		}
		if !strings.Contains(ctx.Request.Header.Get("X-Forwarded-For"), prevForwardedFor) {
			t.Error("X-Forwarded-For didn't contain prior data")
		}

		if c := ctx.Request.Header.Get("Host"); c != "abc.com" {
			t.Errorf("handler got Host header value %q", c)
		}

		ctx.Data(backendStatus, "application/json", []byte(backendResponse))
	})

	proxyOptions := Options{
		Target:           "http://127.0.0.1:9993/proxy",
		Protocol:         config.ProtocolHTTP,
		TargetHostHeader: "abc.com",
		PassHostHeader:   false,
		Endpoint: &target.Endpoint{
			Address: "abc.com",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	proxy, err := New(proxyOptions, nil)
	if err != nil {
		t.Errorf("proxy error: %v", err)
	}
	r.GET("/backend", proxy.ServeHTTP)
	go r.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9993", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()
	cli, _ := client.NewClient()
	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()

	req.Header.Set("Connection", "close")
	req.Header.Set("X-Forwarded-For", prevForwardedFor)
	req.SetConnectionClose()
	req.SetRequestURI("http://localhost:9993/backend")
	_ = cli.Do(context.Background(), req, resp)
	if g, e := resp.StatusCode(), backendStatus; g != e {
		t.Errorf("got res.StatusCode %d; expected %d", g, e)
	}
	if g, e := string(resp.Body()), backendResponse; g != e {
		t.Errorf("got body %q; expected %q", g, e)
	}
}

var proxyQueryTests = []struct {
	baseSuffix string // suffix to add to backend URL
	reqSuffix  string // suffix to add to frontend's request URL
	want       string // what backend should see for final request URL (without ?)
}{
	{"?sta=tic", "", "sta=tic"},
}

func TestReverseProxyQuery(t *testing.T) {
	r := server.New(
		server.WithHostPorts("127.0.0.1:9995"),
		server.WithExitWaitTime(1*time.Second),
	)

	r.GET("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		ctx.Response.Header.Set("X-Got-Query", string(ctx.Request.QueryString()))
		ctx.Data(200, "application/json", []byte("hi"))
	})

	for i, tt := range proxyQueryTests {
		proxyOptions := Options{
			Target:   "http://127.0.0.1:9995/proxy" + tt.baseSuffix,
			Protocol: config.ProtocolHTTP,
			Endpoint: &target.Endpoint{
				Address: "127.0.0.1:9995",
				Weight:  1,
				State:   target.NewState(0, 0),
			},
		}
		proxy, _ := New(proxyOptions, nil)

		r.GET("/backend", proxy.ServeHTTP)
		go r.Spin()
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
			defer cancel()
			_ = r.Shutdown(ctx)
		}()
		assert.Eventually(t, func() bool {
			conn, e := net.DialTimeout("tcp", "127.0.0.1:9995", 100*time.Millisecond)
			if e == nil {
				_ = conn.Close()
				return true
			}
			return false
		}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
		cli, _ := client.NewClient()
		req := protocol.AcquireRequest()
		resp := protocol.AcquireResponse()
		req.SetRequestURI("http://localhost:9995/backend" + tt.reqSuffix)
		_ = cli.Do(context.Background(), req, resp)
		if g, e := resp.Header.Get("X-Got-Query"), tt.want; g != e {
			t.Errorf("%d. got query %q; expected %q", i, g, e)
		}
	}
}

func TestReverseProxy_Post(t *testing.T) {
	const backendResponse = "I am the backend"
	const backendStatus = 200
	requestBody := bytes.Repeat([]byte("a"), 1<<20)

	r := server.New(
		server.WithHostPorts("127.0.0.1:9996"),
		server.WithExitWaitTime(1*time.Second),
	)

	r.POST("/proxy/backend", func(_ context.Context, ctx *app.RequestContext) {
		sluproxy := ctx.Request.Body()
		if len(sluproxy) != len(requestBody) {
			t.Errorf("Backend read %d request body bytes; want %d", len(sluproxy), len(requestBody))
		}
		if !bytes.Equal(sluproxy, requestBody) {
			t.Error("Backend read wrong request body.") // 1MB; omitting details
		}
		ctx.Data(backendStatus, "application/json", []byte(backendResponse))
	})

	proxyOptions := Options{
		Target:   "http://127.0.0.1:9996/proxy",
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9996",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	proxy, _ := New(proxyOptions, nil)

	r.POST("/backend", proxy.ServeHTTP)
	go r.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9996", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()
	cli, _ := client.NewClient()
	req := protocol.AcquireRequest()
	req.SetMethod("POST")
	req.SetBodyRaw(requestBody)
	resp := protocol.AcquireResponse()
	req.SetConnectionClose()
	req.SetRequestURI("http://localhost:9996/backend")
	_ = cli.Do(context.Background(), req, resp)
	if g, e := resp.StatusCode(), backendStatus; g != e {
		t.Errorf("got res.StatusCode %d; expected %d", g, e)
	}
	if g, e := string(resp.Body()), backendResponse; g != e {
		t.Errorf("got body %q; expected %q", g, e)
	}
}

var upgrader = websocket.HertzUpgrader{} // use default options

func TestReverseProxyWebSocket(t *testing.T) {
	// Create a WebSocket server
	wsServer := server.New(
		server.WithHostPorts("127.0.0.1:9998"),
		server.WithExitWaitTime(1*time.Second),
	)
	wsServer.NoHijackConnPool = true

	wsServer.GET("/proxy/websocket", func(_ context.Context, ctx *app.RequestContext) {
		err := upgrader.Upgrade(ctx, func(conn *websocket.Conn) {
			for {
				mt, message, err := conn.ReadMessage()
				if err != nil {
					log.Println("read:", err)
					break
				}
				log.Printf("recv: %s", message)
				err = conn.WriteMessage(mt, message)
				if err != nil {
					log.Println("write:", err)
					break
				}
			}
		})
		if err != nil {
			log.Print("upgrade:", err)
			return
		}
	})

	// Create a proxy
	proxyOptions := Options{
		Target:   "http://127.0.0.1:9998/proxy",
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9998",
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}
	proxy, _ := New(proxyOptions, nil)
	wsServer.GET("/websocket", proxy.ServeHTTP)
	go wsServer.Spin()
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", "127.0.0.1:9998", 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 5*time.Second, 100*time.Millisecond, "Server failed to start")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = wsServer.Shutdown(ctx)
	}()

	// websocket client
	dialer := gwebsocket.DefaultDialer
	connect, resp, err := dialer.Dial("ws://127.0.0.1:9998/websocket", nil)
	if nil != err {
		log.Println(err)
		return
	}
	if resp != nil {
		_ = resp.Body.Close()
	}
	defer connect.Close()

	_ = connect.WriteMessage(websocket.TextMessage, []byte("hello"))
	_, message, err := connect.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "hello", string(message))
}

func TestProxyTags(t *testing.T) {
	proxyOptions := Options{
		Target:           "http://127.0.0.1:9990/proxy",
		Protocol:         config.ProtocolHTTP,
		IsTracingEnabled: true,
		PassHostHeader:   true,
		Endpoint: &target.Endpoint{
			Address: "127.0.0.1:9990",
			Weight:  1,
			Tags: map[string]string{
				"id": "123",
			},
			State: target.NewState(0, 0),
		},
	}

	proxy, err := New(proxyOptions, nil)
	require.NoError(t, err)

	val, found := proxy.Endpoint().Tags["id"]
	assert.True(t, found)
	assert.Equal(t, "123", val)
}

func TestReverseProxyConcurrentURI(t *testing.T) {
	paths := []string{
		"/api/v1/market/index-price?symbol=HYPE_USDT",
		"/api/v1/trade/orders-pend?symbol=USDC_USDT_",
		"/api/v1/market/ticker-24hr?symbol=ETH__USDT",
	}

	// Ensure all test paths have equal length to exercise in-place pool buffer overwrites.
	for i := 1; i < len(paths); i++ {
		require.Len(t, paths[i], len(paths[0]))
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.RequestURI)) //nolint:gosec // test echo server returns the request URI
	}))
	defer upstream.Close()

	lst, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	proxyAddr := lst.Addr().String()

	r := server.New(
		server.WithListener(lst),
		server.WithExitWaitTime(1*time.Second),
	)

	proxyOptions := Options{
		Target:   upstream.URL,
		Protocol: config.ProtocolHTTP,
		Endpoint: &target.Endpoint{
			Address: upstream.Listener.Addr().String(),
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}

	proxy, err := New(proxyOptions, nil)
	require.NoError(t, err)
	defer func() {
		_ = proxy.Close()
	}()

	r.GET("/api/v1/*filepath", proxy.ServeHTTP)
	go r.Spin()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()

	require.Eventually(t, func() bool {
		conn, dialErr := net.DialTimeout("tcp", proxyAddr, 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 2*time.Second, 20*time.Millisecond, "proxy server failed to start")

	cli, err := client.NewClient(client.WithMaxConnsPerHost(128))
	require.NoError(t, err)

	const (
		workers  = 32
		perRoute = 20
	)
	type mismatch struct {
		want string
		got  string
	}
	errCh := make(chan error, workers*perRoute)
	mismatchCh := make(chan mismatch, workers*perRoute)

	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			req := protocol.AcquireRequest()
			resp := protocol.AcquireResponse()
			defer protocol.ReleaseRequest(req)
			defer protocol.ReleaseResponse(resp)

			for i := range perRoute {
				want := paths[(workerID+i)%len(paths)]
				req.Reset()
				resp.Reset()
				req.SetMethod(http.MethodGet)
				req.SetRequestURI(fmt.Sprintf("http://%s%s", proxyAddr, want))

				if doErr := cli.DoTimeout(context.Background(), req, resp, 10*time.Second); doErr != nil {
					errCh <- doErr
					return
				}
				if resp.StatusCode() != http.StatusOK {
					errCh <- fmt.Errorf("%s: status %d", want, resp.StatusCode())
					return
				}
				if got := string(resp.Body()); got != want {
					mismatchCh <- mismatch{want: want, got: got}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	close(mismatchCh)

	for doErr := range errCh {
		t.Fatalf("client request failed: %v", doErr)
	}
	for m := range mismatchCh {
		t.Errorf("upstream URI mismatch: got %q, want %q", m.got, m.want)
	}
}

func TestProxy_SpanAttributesOwnMemory(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	proxy, err := New(Options{
		Target:           upstream.URL,
		ServiceID:        "test-svc",
		Protocol:         config.ProtocolHTTP,
		IsTracingEnabled: true,
		Endpoint: &target.Endpoint{
			Address: upstream.Listener.Addr().String(),
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}, nil)
	require.NoError(t, err)
	defer func() {
		_ = proxy.Close()
	}()

	const (
		firstPath  = "/api/v1/market/index-price?symbol=HYPE_USDT"
		secondPath = "/api/v1/trade/orders-pend?symbol=USDC_USDT_"
	)
	wantURL := upstream.URL + firstPath

	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodGet)
	c.Request.SetRequestURI("http://example.com" + firstPath)

	proxy.ServeHTTP(context.Background(), c)
	require.Equal(t, http.StatusOK, c.Response.StatusCode())

	// Simulate Hertz returning the RequestContext to its pool and reusing it.
	c.Reset()
	c.Request.SetMethod(http.MethodPut)
	c.Request.SetRequestURI(upstream.URL + secondPath)
	_ = c.Request.URI().FullURI()

	spans := exporter.GetSpans()
	require.Len(t, spans, 1)

	attrs := make(map[string]string, len(spans[0].Attributes))
	for _, attr := range spans[0].Attributes {
		attrs[string(attr.Key)] = attr.Value.AsString()
	}

	assert.Equal(t, http.MethodGet, attrs[string(semconv.HTTPRequestMethodKey)])
	assert.Equal(t, wantURL, attrs[string(semconv.URLFullKey)])
}
