package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/nite-coder/blackbear/pkg/cast"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/log"
	"github.com/nite-coder/bifrost/pkg/middleware"
	"github.com/nite-coder/bifrost/pkg/variable"
)

var abortMiiddleware = &AbortMiddleware{}

type initMiddleware struct {
	logger   *slog.Logger
	serverID string
}

func newInitMiddleware(serverID string, logger *slog.Logger) *initMiddleware {
	return &initMiddleware{
		logger:   logger,
		serverID: serverID,
	}
}

func (m *initMiddleware) ServeHTTP(ctx context.Context, c *app.RequestContext) {
	logger := m.logger
	ctx = log.NewContext(ctx, logger)

	defer func() {
		if r := recover(); r != nil {
			var err error
			switch v := r.(type) {
			case error:
				err = v
			default:
				err = fmt.Errorf("%v", v)
			}

			stackTrace := cast.B2S(debug.Stack())
			fullURI := fullURI(&c.Request)
			routeID := variable.GetString(variable.RouteID, c)

			logger.ErrorContext(ctx, "http request recovered",
				slog.String("route_id", routeID),
				slog.String("client_ip", c.ClientIP()),
				slog.String("full_uri", fullURI),
				slog.String("error", err.Error()),
				slog.String("stack", stackTrace),
			)
			c.SetStatusCode(http.StatusInternalServerError)
			c.Abort()
		}
	}()

	// Pack original request fields into one backing slice so tracers reading
	// RequestOriginal after the handler returns are isolated from Hertz buffer reuse.
	hostSrc := c.Request.Host()
	pathSrc := c.Request.Path()
	schemeSrc := c.Request.Scheme()
	querySrc := c.Request.QueryString()
	total := len(hostSrc) + len(pathSrc) + len(schemeSrc) + len(querySrc)

	var host, path, scheme, query []byte
	if total > 0 {
		buf := make([]byte, total)
		off := 0
		if n := len(hostSrc); n > 0 {
			copy(buf[off:], hostSrc)
			host = buf[off : off+n : off+n]
			off += n
		}
		if n := len(pathSrc); n > 0 {
			copy(buf[off:], pathSrc)
			path = buf[off : off+n : off+n]
			off += n
		}
		if n := len(schemeSrc); n > 0 {
			copy(buf[off:], schemeSrc)
			scheme = buf[off : off+n : off+n]
			off += n
		}
		if n := len(querySrc); n > 0 {
			copy(buf[off:], querySrc)
			query = buf[off : off+n : off+n]
		}
	}

	reqOrig := &variable.RequestOriginal{
		ServerID: m.serverID,
		Scheme:   scheme,
		Host:     host,
		Path:     path,
		Protocol: c.Request.Header.GetProtocol(),
		Method:   variable.MethodToString(c.Request.Method()),
		Query:    query,
	}

	c.Set(variable.RequestOrig, reqOrig)

	c.Next(ctx)
}

// FirstRouteMiddleware is a middleware that sets the initial route information.
type FirstRouteMiddleware struct {
	options *variable.RequestRoute
}

func newFirstRouteMiddleware(options *variable.RequestRoute) *FirstRouteMiddleware {
	return &FirstRouteMiddleware{
		options: options,
	}
}

func (m *FirstRouteMiddleware) ServeHTTP(_ context.Context, c *app.RequestContext) {
	c.Set(variable.BifrostRoute, m.options)
}

func loadMiddlewares(middlewareOptions map[string]config.MiddlwareOptions) (map[string]app.HandlerFunc, error) {
	middlewares := map[string]app.HandlerFunc{}
	for id, middlewareOpts := range middlewareOptions {
		if len(id) == 0 {
			return nil, errors.New("middleware ID cannot be empty")
		}

		middlewareOpts.ID = id

		if len(middlewareOpts.Type) == 0 {
			return nil, fmt.Errorf("middleware type cannot be empty for middleware ID: %s", middlewareOpts.ID)
		}

		handler := middleware.Factory(middlewareOpts.Type)

		if handler == nil {
			return nil, fmt.Errorf(
				"middleware type '%s' was not found in middleware id: '%s'",
				middlewareOpts.Type,
				middlewareOpts.ID,
			)
		}

		m, err := handler(middlewareOpts.Params)
		if err != nil {
			return nil, fmt.Errorf(
				"middleware type '%s' params is invalid in middleware id: '%s'. error: %w",
				middlewareOpts.Type,
				middlewareOpts.ID,
				err,
			)
		}

		middlewares[middlewareOpts.ID] = m
	}

	return middlewares, nil
}

// AbortMiddleware is a middleware that aborts the request.
type AbortMiddleware struct{}

func (m *AbortMiddleware) ServeHTTP(_ context.Context, c *app.RequestContext) {
	c.Abort()
}
