package http

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/client"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/target"
)

// setupHTTP2Server starts a test server that supports ONLY HTTP/2 (via TLS).
func setupHTTP2Server(_ *testing.T, handler http.HandlerFunc) (*httptest.Server, string) {
	ts := httptest.NewUnstartedServer(handler)
	ts.EnableHTTP2 = true
	ts.StartTLS()
	return ts, ts.URL
}

func TestProxy_HTTP2_Basic(t *testing.T) {
	const backendResponse = "I am the HTTP/2 backend"

	ts, url := setupHTTP2Server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("upstream got proto %d.%d; want 2.0", r.ProtoMajor, r.ProtoMinor)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(backendResponse))
	})
	defer ts.Close()

	lst, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lst.Addr().String()

	r := server.New(server.WithListener(lst))

	proxyOptions := Options{
		Target:   url,
		Protocol: config.ProtocolHTTP2,
		Endpoint: &target.Endpoint{
			Address: url,
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}

	// Create a client with native TLS config
	clientOpts := ClientOptions{
		IsHTTP2: true,
		HZOptions: append(DefaultClientOptions(),
			client.WithTLSConfig(&tls.Config{InsecureSkipVerify: true}), /* #nosec G402 */
		),
	}
	hClient, err := NewClient(clientOpts)
	require.NoError(t, err)

	proxy, err := New(proxyOptions, hClient)
	require.NoError(t, err)

	r.GET("/backend", proxy.ServeHTTP)

	go r.Spin()

	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()

	c, _ := client.NewClient()
	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()
	req.SetMethod("GET")
	req.SetRequestURI(fmt.Sprintf("http://%s/backend", addr))

	err = c.Do(context.Background(), req, resp)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode())
	assert.Equal(t, backendResponse, string(resp.Body()))
}

func TestProxy_HTTP2_GRPC_Trailers(t *testing.T) {
	ts, url := setupHTTP2Server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
		w.WriteHeader(http.StatusOK)

		_, _ = w.Write([]byte("grpc body"))

		w.Header().Set("Grpc-Status", "0")
		w.Header().Set("Grpc-Message", "ok")
	})
	defer ts.Close()

	lst, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lst.Addr().String()

	r := server.New(server.WithListener(lst))

	proxyOptions := Options{
		Target:   url,
		Protocol: config.ProtocolHTTP2,
		Endpoint: &target.Endpoint{
			Address: url,
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}

	// Create a client with native TLS config
	clientOpts := ClientOptions{
		IsHTTP2: true,
		HZOptions: append(DefaultClientOptions(),
			client.WithTLSConfig(&tls.Config{InsecureSkipVerify: true}), /* #nosec G402 */
		),
	}
	hClient, err := NewClient(clientOpts)
	require.NoError(t, err)

	proxy, err := New(proxyOptions, hClient)
	require.NoError(t, err)

	r.POST("/grpc", proxy.ServeHTTP)
	go r.Spin()

	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	}()

	// Wait for server to start
	assert.Eventually(t, func() bool {
		conn, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			_ = conn.Close()
			return true
		}
		return false
	}, 2*time.Second, 100*time.Millisecond)

	c, _ := client.NewClient()
	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()
	req.SetMethod("POST")
	req.SetRequestURI(fmt.Sprintf("http://%s/grpc", addr))

	err = c.Do(context.Background(), req, resp)
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, resp.StatusCode())
	assert.Equal(t, "application/grpc", resp.Header.Get("Content-Type"))

	// Verify Trailers
	status := resp.Header.Get("Grpc-Status")
	message := resp.Header.Get("Grpc-Message")

	assert.Equal(t, "0", status, "Grpc-Status should be 0")
	assert.Equal(t, "ok", message, "Grpc-Message should be ok")
}

// TestH2UpstreamBaseline verifies that the stdlib http.Client can talk to the test server as H2.
func TestH2UpstreamBaseline(t *testing.T) {
	ts, url := setupHTTP2Server(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Proto", r.Proto)
		w.Header().Set("Trailer", "X-Trailer")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		w.Header().Set("X-Trailer", "trailers-ready")
	})
	defer ts.Close()

	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, /* #nosec G402 */
			ForceAttemptHTTP2: true,
		},
	}

	resp, err := httpClient.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, "HTTP/2.0", resp.Header.Get("X-Proto"))

	_, _ = io.ReadAll(resp.Body)
	assert.Equal(t, "trailers-ready", resp.Trailer.Get("X-Trailer"))
}

func TestProxy_HTTP2_Timeout(t *testing.T) {
	ts, url := setupHTTP2Server(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond) // Longer than client timeout
		w.WriteHeader(http.StatusOK)
	})
	defer ts.Close()

	clientOpts := ClientOptions{
		IsHTTP2: true,
		HZOptions: append(DefaultClientOptions(),
			client.WithTLSConfig(&tls.Config{InsecureSkipVerify: true}), /* #nosec G402 */
		),
	}
	hClient, err := NewClient(clientOpts)
	require.NoError(t, err)

	req := protocol.AcquireRequest()
	resp := protocol.AcquireResponse()
	req.SetRequestURI(url)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err = hClient.Do(ctx, req, resp)
	require.Error(t, err)
}

func newSelfSignedH2TLSConfig(t *testing.T) tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	return tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		NextProtos:   []string{"h2"},
	}
}

func TestProxy_HTTP2_EarlyReplyOwnsRequestBody(t *testing.T) {
	t.Parallel()

	const bodySize = 2 << 20 // 2 MiB, larger than the initial HTTP/2 flow-control window
	type serverResult struct {
		total int
		bad   int
		err   error
	}

	tlsCfg := newSelfSignedH2TLSConfig(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tlsCfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	resultCh := make(chan serverResult, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			resultCh <- serverResult{err: acceptErr}
			return
		}
		defer conn.Close()

		preface := make([]byte, len(http2.ClientPreface))
		if _, readErr := io.ReadFull(conn, preface); readErr != nil {
			resultCh <- serverResult{err: readErr}
			return
		}
		fr := http2.NewFramer(conn, conn)
		if writeErr := fr.WriteSettings(); writeErr != nil {
			resultCh <- serverResult{err: writeErr}
			return
		}

		var hbuf bytes.Buffer
		enc := hpack.NewEncoder(&hbuf)
		_ = enc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
		_ = enc.WriteField(hpack.HeaderField{Name: "content-length", Value: "0"})
		hdrBytes := append([]byte(nil), hbuf.Bytes()...)

		var res serverResult
		replied := false
		for {
			f, frameErr := fr.ReadFrame()
			if frameErr != nil {
				res.err = frameErr
				resultCh <- res
				return
			}
			switch frame := f.(type) {
			case *http2.SettingsFrame:
				if !frame.IsAck() {
					_ = fr.WriteSettingsAck()
				}
			case *http2.HeadersFrame:
				if !replied {
					replied = true
					// Reply with 200 and END_STREAM immediately, leaving the request body open.
					_ = fr.WriteHeaders(http2.HeadersFrameParam{
						StreamID:      frame.StreamID,
						BlockFragment: hdrBytes,
						EndHeaders:    true,
						EndStream:     true,
					})
					_ = fr.WriteWindowUpdate(0, bodySize)
					_ = fr.WriteWindowUpdate(frame.StreamID, bodySize)
				}
			case *http2.DataFrame:
				data := frame.Data()
				res.total += len(data)
				res.bad += len(data) - bytes.Count(data, []byte{'A'})
				if frame.StreamEnded() {
					resultCh <- res
					return
				}
			case *http2.RSTStreamFrame:
				res.err = fmt.Errorf("unexpected RST_STREAM: %v", frame.ErrCode)
				resultCh <- res
				return
			}
		}
	}()

	targetURL := "https://" + ln.Addr().String()
	clientOpts := ClientOptions{
		IsHTTP2: true,
		HZOptions: append(DefaultClientOptions(),
			client.WithTLSConfig(&tls.Config{InsecureSkipVerify: true}), /* #nosec G402 */
		),
	}
	hClient, err := NewClient(clientOpts)
	require.NoError(t, err)
	t.Cleanup(hClient.CloseIdleConnections)

	proxy, err := New(Options{
		Target:   targetURL,
		Protocol: config.ProtocolHTTP2,
		Endpoint: &target.Endpoint{
			Address: targetURL,
			Weight:  1,
			State:   target.NewState(0, 0),
		},
	}, hClient)
	require.NoError(t, err)

	c := app.NewContext(0)
	c.Request.SetMethod(http.MethodPost)
	c.Request.SetRequestURI("/early")
	c.Request.SetBody(bytes.Repeat([]byte{'A'}, bodySize))
	alias := c.Request.Body()

	proxy.ServeHTTP(context.Background(), c)
	assert.Equal(t, http.StatusOK, c.Response.StatusCode())

	// Overwrite the request body buffer as soon as the handler returns.
	for i := range alias {
		alias[i] = 'B'
	}

	select {
	case res := <-resultCh:
		require.NoError(t, res.err)
		assert.Equal(t, bodySize, res.total)
		assert.Equal(t, 0, res.bad, "upstream must receive only bytes from the original request")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP/2 upstream to finish reading request body")
	}
}
