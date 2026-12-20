package gateway

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/log"
	_ "github.com/nite-coder/bifrost/pkg/middleware/cors"
	"github.com/nite-coder/bifrost/pkg/variable"
)

func BenchmarkSaveByte(b *testing.B) {
	path := []byte(`/spot/orders/xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`)

	c := app.NewContext(0)

	b.ReportAllocs()

	for b.Loop() {
		b := []byte{}
		copy(b, path)
		c.Set(variable.HTTPRequestPath, b)
	}
}

func BenchmarkSaveString(b *testing.B) {
	path := []byte(`/spot/orders/xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`)

	c := app.NewContext(0)

	b.ReportAllocs()

	for b.Loop() {
		p := string(path)
		c.Set(variable.HTTPRequestPath, p)
	}
}

func TestPanicMiddleware(t *testing.T) {
	ctx := context.Background()

	hzCtx := app.NewContext(0)

	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/test")

	logger := log.FromContext(ctx)
	m := newInitMiddleware("test", logger)

	hzCtx.SetHandlers([]app.HandlerFunc{func(_ context.Context, _ *app.RequestContext) {
		panic("test panic")
	}})

	m.ServeHTTP(ctx, hzCtx)

	assert.Equal(t, 500, hzCtx.Response.StatusCode())
}

func TestLoadMiddlewares(t *testing.T) {
	t.Run("empty middleware ID", func(t *testing.T) {
		middlewareOptions := map[string]config.MiddlwareOptions{
			"": {
				Type: "cors",
			},
		}

		_, err := loadMiddlewares(middlewareOptions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "middleware ID cannot be empty")
	})

	t.Run("empty middleware type", func(t *testing.T) {
		middlewareOptions := map[string]config.MiddlwareOptions{
			"test_middleware": {
				Type: "",
			},
		}

		_, err := loadMiddlewares(middlewareOptions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "middleware type cannot be empty")
	})

	t.Run("unknown middleware type", func(t *testing.T) {
		middlewareOptions := map[string]config.MiddlwareOptions{
			"test_middleware": {
				Type: "unknown_type",
			},
		}

		_, err := loadMiddlewares(middlewareOptions)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "was not found")
	})

	t.Run("successful middleware loading", func(t *testing.T) {
		middlewareOptions := map[string]config.MiddlwareOptions{
			"cors_middleware": {
				Type: "cors",
			},
		}

		middlewares, err := loadMiddlewares(middlewareOptions)
		require.NoError(t, err)
		assert.Len(t, middlewares, 1)
		assert.NotNil(t, middlewares["cors_middleware"])
	})
}

func TestAbortMiddleware(t *testing.T) {
	ctx := context.Background()
	hzCtx := app.NewContext(0)

	m := &AbortMiddleware{}
	m.ServeHTTP(ctx, hzCtx)

	assert.True(t, hzCtx.IsAborted())
}

func TestFirstRouteMiddleware(t *testing.T) {
	ctx := context.Background()
	hzCtx := app.NewContext(0)

	routeOpts := &variable.RequestRoute{
		RouteID:   "test_route",
		ServiceID: "test_service",
	}

	m := newFirstRouteMiddleware(routeOpts)
	m.ServeHTTP(ctx, hzCtx)

	storedRoute, exists := hzCtx.Get(variable.BifrostRoute)
	assert.True(t, exists)
	assert.Equal(t, routeOpts, storedRoute)
}

func TestInitMiddleware_RequestOriginalIsolation(t *testing.T) {
	ctx := context.Background()
	hzCtx := app.NewContext(0)
	hzCtx.Request.SetMethod("POST")
	hzCtx.Request.SetRequestURI("https://api.example.com/v1/orders?symbol=BTCUSDT")
	hzCtx.Request.Header.SetProtocol("HTTP/1.1")
	hzCtx.Request.Header.SetHost("api.example.com")

	m := newInitMiddleware("apiv1", log.FromContext(ctx))
	hzCtx.SetHandlers([]app.HandlerFunc{func(_ context.Context, c *app.RequestContext) {
		// Mutate the request as downstream middleware may do before tracer.Finish runs.
		c.Request.SetRequestURI("http://other.local/mutated?x=1")
		c.Request.Header.SetHost("other.local")
	}})
	m.ServeHTTP(ctx, hzCtx)

	val, exists := hzCtx.Get(variable.RequestOrig)
	require.True(t, exists)
	orig, ok := val.(*variable.RequestOriginal)
	require.True(t, ok)

	assert.Equal(t, "apiv1", orig.ServerID)
	assert.Equal(t, "POST", orig.Method)
	assert.Equal(t, "HTTP/1.1", orig.Protocol)
	assert.Equal(t, "https", string(orig.Scheme))
	assert.Equal(t, "api.example.com", string(orig.Host))
	assert.Equal(t, "/v1/orders", string(orig.Path))
	assert.Equal(t, "symbol=BTCUSDT", string(orig.Query))

	// Slices are capped to their own length so appending cannot overwrite adjacent fields.
	assert.Equal(t, len(orig.Host), cap(orig.Host))
	assert.Equal(t, len(orig.Path), cap(orig.Path))
	assert.Equal(t, len(orig.Scheme), cap(orig.Scheme))
	assert.Equal(t, len(orig.Query), cap(orig.Query))
}
