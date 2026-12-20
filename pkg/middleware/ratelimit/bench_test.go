package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/variable"
)

func BenchmarkServeHTTP(b *testing.B) {
	mw, err := NewMiddleware(Options{
		Strategy:   Local,
		LimitBy:    "ip:$client_ip:$http.request.path",
		Limit:      1_000_000_000,
		WindowSize: time.Minute,
	})
	require.NoError(b, err)

	c := app.NewContext(0)
	c.SetClientIPFunc(func(_ *app.RequestContext) string { return "10.0.0.1" })
	c.Request.SetMethod("GET")
	c.Request.SetRequestURI("http://api.example.com/api/v1/orders")
	c.Set(variable.RequestOrig, &variable.RequestOriginal{
		ServerID: "apiv1",
		Method:   "GET",
		Path:     []byte("/api/v1/orders"),
	})
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.SetIndex(-1)
		mw.ServeHTTP(ctx, c)
	}
}
