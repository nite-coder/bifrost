package setvars

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func BenchmarkServeHTTP(b *testing.B) {
	mw := NewMiddleware([]*Options{
		{
			Key:   "route",
			Value: "/api/v1/orders",
		},
		{
			Key:     "user_id",
			Value:   "$http.request.header.x-user-id",
			Default: "anon",
		},
	})

	c := app.NewContext(0)
	c.Request.Header.Set("X-User-Id", "42")
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		mw.ServeHTTP(ctx, c)
	}
}
