package replacepath

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func BenchmarkServeHTTP(b *testing.B) {
	ctx := context.Background()

	b.Run("WithDirective", func(b *testing.B) {
		mw := NewMiddleware("/v2/$var.name/items")
		c := app.NewContext(0)
		c.Set("name", "orders")
		c.Request.URI().SetPath("/foo")

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			c.SetIndex(-1)
			mw.ServeHTTP(ctx, c)
		}
	})

	b.Run("Literal", func(b *testing.B) {
		mw := NewMiddleware("/v2/orders/items")
		c := app.NewContext(0)
		c.Request.URI().SetPath("/foo")

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			c.SetIndex(-1)
			mw.ServeHTTP(ctx, c)
		}
	})
}
