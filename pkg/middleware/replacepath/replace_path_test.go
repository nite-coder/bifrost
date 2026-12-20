package replacepath

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nite-coder/bifrost/pkg/middleware"
)

func TestReplacePath(t *testing.T) {
	_ = Init()
	h := middleware.Factory("replace_path")

	params := map[string]any{
		"path": "/api/v1/hello",
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()

	hzCtx := app.NewContext(0)
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/foo")
	m(ctx, hzCtx)

	assert.Equal(t, "/api/v1/hello", string(hzCtx.Request.Path()))
}

func TestReplacePathWithDirective(t *testing.T) {
	h := middleware.Factory("replace_path")

	params := map[string]any{
		"path": "/api/v1/hello/$var.name",
	}

	m, err := h(params)
	require.NoError(t, err)

	ctx := context.Background()

	hzCtx := app.NewContext(0)
	hzCtx.Set("name", "bifrost")
	hzCtx.Request.SetMethod("GET")
	hzCtx.Request.URI().SetPath("/foo")
	m(ctx, hzCtx)

	assert.Equal(t, "/api/v1/hello/bifrost", string(hzCtx.Request.Path()))
}

func TestReplacePath_Equivalence(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "literal adds leading slash",
			path: "api/v1/hello",
			want: "/api/v1/hello",
		},
		{
			name: "missing directive renders empty",
			path: "/v2/$var.missing/items",
			want: "/v2/items",
		},
		{
			name: "repeated directives",
			path: "/$var.ns/$var.ns",
			want: "/prod/prod",
		},
		{
			name: "unknown directive renders empty",
			path: "/v2/$unknown/tail",
			want: "/v2/tail",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMiddleware(tt.path)
			c := app.NewContext(0)
			c.Set("ns", "prod")
			c.Request.URI().SetPath("/orig")
			m.ServeHTTP(context.Background(), c)
			assert.Equal(t, tt.want, string(c.Request.Path()))
		})
	}
}
