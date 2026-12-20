package addprefix

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func BenchmarkServeHTTP(b *testing.B) {
	ctx := context.Background()

	b.Run("WithDirective", func(b *testing.B) {
		mw := NewMiddleware("/api/$var.ver")
		c := app.NewContext(0)
		c.Set("ver", "v1")
		c.Request.URI().SetPath("/orders")

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			c.Request.URI().SetPath("/orders")
			c.SetIndex(-1)
			mw.ServeHTTP(ctx, c)
		}
	})

	b.Run("Literal", func(b *testing.B) {
		mw := NewMiddleware("/api/v1")
		c := app.NewContext(0)
		c.Request.URI().SetPath("/orders")

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			c.Request.URI().SetPath("/orders")
			c.SetIndex(-1)
			mw.ServeHTTP(ctx, c)
		}
	})
}
