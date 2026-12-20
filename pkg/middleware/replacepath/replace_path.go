package replacepath

import (
	"context"
	"errors"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

// Config defines the configuration for the replace_path middleware.
type Config struct {
	Path string `mapstructure:"path"`
}

// Init registers the replace_path middleware.
func Init() error {
	return middleware.Register([]string{"replace_path"}, func(cfg Config) (app.HandlerFunc, error) {
		if cfg.Path == "" {
			return nil, errors.New("path field is not set")
		}
		m := NewMiddleware(cfg.Path)
		return m.ServeHTTP, nil
	})
}

// Middleware is a middleware that replaces the request path.
type Middleware struct {
	tmpl    *variable.Template
	newPath []byte
}

// NewMiddleware creates a new ReplacePathMiddleware instance.
func NewMiddleware(newPath string) *Middleware {
	if !strings.HasPrefix(newPath, "/") {
		newPath = "/" + newPath
	}
	return &Middleware{
		newPath: []byte(newPath),
		tmpl:    variable.ParseTemplate(newPath),
	}
}

func (m *Middleware) ServeHTTP(ctx context.Context, c *app.RequestContext) {
	if m.tmpl.HasDirectives() {
		buf := bytebufferpool.Get()
		buf.B = m.tmpl.Append(buf.B, c)
		c.Request.URI().SetPathBytes(buf.B)
		bytebufferpool.Put(buf)
	} else {
		c.Request.URI().SetPathBytes(m.newPath)
	}
	c.Next(ctx)
}
