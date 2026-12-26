package compression

import (
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/nite-coder/blackbear/pkg/cast"
	"golang.org/x/net/http/httpguts"

	"github.com/nite-coder/bifrost/pkg/middleware"
)

const (
	defaultGzipLevel   = 6
	defaultBrotliLevel = 4
	defaultMinLength   = 1024
	maxLength          = 8 << 20
)

// Options defines the configuration for the compression middleware.
type Options struct {
	// BrotliLevel is a pointer because 0 is a valid Brotli level; nil means the default.
	BrotliLevel *int `mapstructure:"brotli_level"`
	// MinLength is the smallest body, in bytes, that is compressed; nil means the default.
	MinLength *int `mapstructure:"min_length"`
	// Level is the gzip level; 0 means the default.
	Level         int      `mapstructure:"level"`
	ExcludedPaths []string `mapstructure:"excluded_paths"`
}

// Middleware is a middleware that compresses the response body.
type Middleware struct {
	// encodings is ordered by preference: the first one wins when the client accepts several equally.
	encodings     []encoding
	excludedPaths []string
	minLength     int
}

// NewMiddleware creates a new CompressionMiddleware instance.
func NewMiddleware(options Options) (*Middleware, error) {
	gzipLevel := options.Level
	if gzipLevel == 0 {
		gzipLevel = defaultGzipLevel
	}
	if gzipLevel < gzip.BestSpeed || gzipLevel > gzip.BestCompression {
		return nil, fmt.Errorf(
			"compression: level must be between %d and %d, got %d",
			gzip.BestSpeed, gzip.BestCompression, gzipLevel,
		)
	}

	brotliLevel := valueOr(options.BrotliLevel, defaultBrotliLevel)
	if brotliLevel < brotli.BestSpeed || brotliLevel > brotli.BestCompression {
		return nil, fmt.Errorf(
			"compression: brotli_level must be between %d and %d, got %d",
			brotli.BestSpeed, brotli.BestCompression, brotliLevel,
		)
	}

	minLength := valueOr(options.MinLength, defaultMinLength)
	if minLength < 0 || minLength > maxLength {
		return nil, fmt.Errorf("compression: min_length must be between 0 and %d, got %d", maxLength, minLength)
	}

	return &Middleware{
		encodings: []encoding{
			{name: "br", writers: brotliWriters[brotliLevel]},
			{name: "gzip", writers: gzipWriters[gzipLevel]},
		},
		excludedPaths: options.ExcludedPaths,
		minLength:     minLength,
	}, nil
}

func (m *Middleware) ServeHTTP(ctx context.Context, c *app.RequestContext) {
	if !m.isRequestEligible(&c.Request) {
		return
	}

	// A proxy rewrites the request, so everything needed from it is read before the next handler.
	accepted := negotiate(&c.Request.Header, m.encodings)

	c.Next(ctx)

	resp := &c.Response
	if resp.StatusCode() == http.StatusNotModified {
		// A 304 repeats the Vary of the 200 it stands for (RFC 9110, section 15.4.5). It has no body
		// and often no content type, so those cannot decide here.
		if allowsCompression(resp) {
			addVaryAcceptEncoding(&resp.Header)
		}
		return
	}
	if !m.isResponseEligible(resp) {
		return
	}

	if accepted != nil && !accepted.compress(resp) {
		return
	}
	addVaryAcceptEncoding(&resp.Header)
}

func (m *Middleware) isRequestEligible(req *protocol.Request) bool {
	if req.Header.IsHead() ||
		httpguts.HeaderValuesContainsToken(req.Header.GetAll("Connection"), "Upgrade") ||
		strings.Contains(req.Header.Get("Accept"), contentTypeEventStream) {
		return false
	}

	path := cast.B2S(req.URI().Path())
	for _, excludedPath := range m.excludedPaths {
		if strings.EqualFold(path, excludedPath) {
			return false
		}
	}

	return true
}

func valueOr(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

// Init registers the compression middleware.
func Init() error {
	return middleware.Register([]string{"compression"}, func(opts Options) (app.HandlerFunc, error) {
		m, err := NewMiddleware(opts)
		if err != nil {
			return nil, err
		}
		return m.ServeHTTP, nil
	})
}
