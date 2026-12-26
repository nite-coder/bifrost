package compression

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware"
)

func newRequestContext(method, path string, headers map[string]string, body []byte) *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetMethod(method)
	c.Request.URI().SetPath(path)
	for k, v := range headers {
		c.Request.Header.Set(k, v)
	}
	if body != nil {
		c.Response.SetBody(body)
	}
	return c
}

func TestCompressesResponse(t *testing.T) {
	_ = Init()
	h := middleware.Factory("compression")
	mw, err := h(nil)
	require.NoError(t, err)

	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
	}
	c := newRequestContext("POST", "/test", headers, nil)

	// Set a response body before calling ServeHTTP
	c.Data(200, "application/json", jsonBody(4096))

	mw(ctx, c)

	assert.Equal(t, "gzip", string(c.Response.Header.Peek("Content-Encoding")))
	assert.Equal(t, "Accept-Encoding", string(c.Response.Header.Peek("Vary")))
	assert.NotEqual(t, jsonBody(4096), c.Response.Body())
	assert.NotEmpty(t, c.Response.Body())
}

func TestSkipsIfAlreadyCompressed(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
	}
	c := newRequestContext("GET", "/test", headers, []byte("hello world"))

	// Set a response body before calling ServeHTTP
	c.Response.SetBody([]byte("hello world"))
	c.Response.Header.Set("Content-Encoding", "gzip")

	mw.ServeHTTP(ctx, c)

	// Should not double compress, so body remains unchanged
	assert.Equal(t, "gzip", string(c.Response.Header.Peek("Content-Encoding")))
	assert.Equal(t, []byte("hello world"), c.Response.Body())
}

func TestSkipsIfNotAcceptedEncoding(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "deflate",
	}
	c := newRequestContext("GET", "/test", headers, nil)

	c.Response.SetBody([]byte("hello world"))

	mw.ServeHTTP(ctx, c)

	assert.Empty(t, c.Response.Header.Peek("Content-Encoding"))
	assert.Equal(t, []byte("hello world"), c.Response.Body())
}

func TestSkipsIfConnectionUpgrade(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
		"Connection":      "Upgrade",
	}
	c := newRequestContext("GET", "/test", headers, nil)

	c.Response.SetBody([]byte("hello world"))

	mw.ServeHTTP(ctx, c)

	assert.Empty(t, c.Response.Header.Peek("Content-Encoding"))
	assert.Equal(t, []byte("hello world"), c.Response.Body())
}

func TestSkipsIfEventStream(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
		"Accept":          "text/event-stream",
	}
	c := newRequestContext("GET", "/test", headers, nil)

	c.Response.SetBody([]byte("hello world"))

	mw.ServeHTTP(ctx, c)

	assert.Empty(t, c.Response.Header.Peek("Content-Encoding"))
	assert.Equal(t, []byte("hello world"), c.Response.Body())
}

func TestSkipsIfExcludedPath(t *testing.T) {
	opts := Options{
		Level:         1,
		ExcludedPaths: []string{"/excluded"},
	}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
	}
	c := newRequestContext("GET", "/excluded", headers, nil)

	c.Response.SetBody([]byte("hello world"))

	mw.ServeHTTP(ctx, c)

	assert.Empty(t, c.Response.Header.Peek("Content-Encoding"))
	assert.Equal(t, []byte("hello world"), c.Response.Body())
}

func TestNoBody(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "gzip",
	}
	c := newRequestContext("POST", "/test", headers, nil)

	mw.ServeHTTP(ctx, c)

	assert.Empty(t, c.Response.Header.Peek("Content-Encoding"))
	assert.Empty(t, c.Response.Header.Peek("Vary"))
	assert.Empty(t, c.Response.Body())
}

func TestWildcardAcceptEncoding(t *testing.T) {
	opts := Options{Level: 1}
	mw, err := NewMiddleware(opts)
	require.NoError(t, err)
	ctx := context.Background()

	headers := map[string]string{
		"Accept-Encoding": "*",
	}
	c := newRequestContext("GET", "/test", headers, nil)

	c.Data(200, "application/json", jsonBody(4096))

	mw.ServeHTTP(ctx, c)

	assert.Equal(t, "br", string(c.Response.Header.Peek("Content-Encoding")))
	assert.Equal(t, "Accept-Encoding", string(c.Response.Header.Peek("Vary")))
	assert.NotEqual(t, jsonBody(4096), c.Response.Body())
	assert.NotEmpty(t, c.Response.Body())
}

func TestRejectsInvalidOptions(t *testing.T) {
	tests := []struct {
		name   string
		params map[string]any
	}{
		{name: "level below range", params: map[string]any{"level": -1}},
		{name: "level above range", params: map[string]any{"level": 10}},
		{name: "brotli_level below range", params: map[string]any{"brotli_level": -1}},
		{name: "brotli_level above range", params: map[string]any{"brotli_level": 12}},
		{name: "min_length below range", params: map[string]any{"min_length": -1}},
		{name: "min_length above range", params: map[string]any{"min_length": 8<<20 + 1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_ = Init()
			_, err := middleware.Factory("compression")(tt.params)
			assert.Error(t, err)
		})
	}
}

func TestAcceptsOptionBounds(t *testing.T) {
	for _, params := range []map[string]any{
		{"level": 1, "brotli_level": 0, "min_length": 0},
		{"level": 9, "brotli_level": 11, "min_length": 4096},
	} {
		for _, encoding := range []string{"br", "gzip"} {
			c := serve(t, params, acceptEncoding(encoding), func(c *app.RequestContext) {
				c.Data(200, "application/json", jsonBody(4096))
			})

			assert.Equal(t, encoding, c.Response.Header.Get("Content-Encoding"))
			assert.JSONEq(t, string(jsonBody(4096)), string(decode(t, encoding, c.Response.Body())))
		}
	}
}

func TestLevelsAreUsed(t *testing.T) {
	want := []byte(strings.Repeat("The quick brown fox jumps over the lazy dog, then 0123456789 more.\n", 40) +
		strings.Repeat("Pack my box with five dozen liquor jugs; the quick brown fox again.\n", 40))
	size := func(encoding string, params map[string]any) int {
		c := serve(t, params, acceptEncoding(encoding), func(c *app.RequestContext) {
			c.Data(200, "text/plain", want)
		})
		return len(c.Response.Body())
	}

	assert.Less(t, size("gzip", map[string]any{"level": 9}), size("gzip", map[string]any{"level": 1}))
	assert.Less(t, size("br", map[string]any{"brotli_level": 11}), size("br", map[string]any{"brotli_level": 0}))
	assert.Equal(t, size("gzip", map[string]any{"level": 6}), size("gzip", nil))
	assert.Equal(t, size("br", map[string]any{"brotli_level": 4}), size("br", nil))
}

func newHandler(t *testing.T, params map[string]any) app.HandlerFunc {
	t.Helper()
	_ = Init()
	handler, err := middleware.Factory("compression")(params)
	require.NoError(t, err)
	return handler
}

func serve(
	t *testing.T,
	params map[string]any,
	request func(c *app.RequestContext),
	respond func(c *app.RequestContext),
) *app.RequestContext {
	t.Helper()
	return run(t, newHandler(t, params), request, respond)
}

func run(
	t *testing.T,
	handler app.HandlerFunc,
	request func(c *app.RequestContext),
	respond func(c *app.RequestContext),
) *app.RequestContext {
	t.Helper()
	c := app.NewContext(0)
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI("/data")
	c.Response.Header.SetNoDefaultDate(true)
	request(c)
	c.SetHandlers(app.HandlersChain{handler, respondWith(respond)})
	c.Next(t.Context())
	return c
}

func respondWith(respond func(c *app.RequestContext)) app.HandlerFunc {
	return func(_ context.Context, c *app.RequestContext) { respond(c) }
}

func acceptEncoding(value string) func(c *app.RequestContext) {
	return func(c *app.RequestContext) { c.Request.Header.Set("Accept-Encoding", value) }
}

func newWriter(out *bytes.Buffer) network.Writer {
	return network.NewWriter(io.Writer(out))
}
