package accesslog

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/pkg/config"
	"github.com/nite-coder/bifrost/pkg/timecache"
	"github.com/nite-coder/bifrost/pkg/variable"
)

var grpcContentType = []byte("application/grpc")

const (
	statusClientClosedRequest = 499
	minPrintableChar          = 32
	maxPrintableChar          = 126
	decimalBase               = 10
	hexBase                   = 16
	escapeAllocFactor         = 2
)

// Tracer is used to record access logs.
type Tracer struct {
	writer  *BufferedLogger
	options config.AccessLogOptions
	tmpl    *variable.Template
}

// NewTracer creates a new access log tracer with given options.
func NewTracer(opts config.AccessLogOptions) (*Tracer, error) {
	if opts.TimeFormat == "" {
		opts.TimeFormat = time.DateTime
	}
	words := strings.Fields(opts.Template)
	opts.Template = strings.Join(words, " ") + "\n"
	bufferedLogger, err := NewBufferedLogger(opts)
	if err != nil {
		return nil, err
	}
	tracer := &Tracer{
		options: opts,
		tmpl:    variable.ParseTemplate(opts.Template),
		writer:  bufferedLogger,
	}
	return tracer, nil
}

// Start implements the tracer.Tracer interface.
func (t *Tracer) Start(ctx context.Context, _ *app.RequestContext) context.Context {
	return ctx
}

// Finish implements the tracer.Tracer interface.
func (t *Tracer) Finish(_ context.Context, c *app.RequestContext) {
	httpStats := c.GetTraceInfo().Stats()
	if httpStats.GetEvent(stats.HTTPStart) == nil {
		// if the request is closed, the `Finish` is called, and HTTPStart event will be nil
		return
	}

	buf := bytebufferpool.Get()
	defer bytebufferpool.Put(buf)

	var (
		timeCached bool
		now        time.Time
	)

	buf.B = t.tmpl.AppendFunc(buf.B, c, func(dst []byte, key string, ctx *app.RequestContext) ([]byte, bool) {
		switch key {
		case variable.Time:
			if !timeCached {
				now = timecache.Now()
				timeCached = true
			}
			return now.AppendFormat(dst, t.options.TimeFormat), true
		case variable.HTTPRequestBody:
			if bytes.Equal(ctx.Request.Header.ContentType(), grpcContentType) {
				return dst, true
			}
			return appendEscaped(dst, ctx.Request.Body(), t.options.Escape), true
		case variable.HTTPResponseStatusCode:
			status := ctx.Response.StatusCode()
			// this case for http2 client disconnected
			if statErr := httpStats.Error(); statErr != nil && statErr.Error() == "client disconnected" {
				status = statusClientClosedRequest
			}
			return strconv.AppendInt(dst, int64(status), decimalBase), true
		default:
			return dst, false
		}
	})

	t.writer.WriteBytes(buf.B)
}

// Close closes the tracer's writer.
func (t *Tracer) Close() error {
	if strings.EqualFold(t.options.Output, "stderr") {
		return nil
	}
	err := t.writer.Close()
	if err != nil {
		slog.Debug("failed to close access log writer", "error", err)
	}
	return err
}

func escape(s string, escapeType config.EscapeType) string {
	if len(s) == 0 {
		return s
	}
	switch escapeType {
	case config.DefaultEscape:
		return string(appendEscapeString(nil, []byte(s)))
	case config.JSONEscape:
		return escapeJSON(s)
	default:
		return s
	}
}

func appendEscaped(dst, s []byte, escapeType config.EscapeType) []byte {
	if len(s) == 0 {
		return dst
	}
	switch escapeType {
	case config.DefaultEscape:
		return appendEscapeString(dst, s)
	case config.JSONEscape:
		return appendEscapeJSON(dst, s)
	default:
		return append(dst, s...)
	}
}

// appendEscapeString escapes special characters as lowercase unpadded \xHH sequences.
func appendEscapeString(dst, s []byte) []byte {
	for i := range s {
		c := s[i]
		if c == '"' || c == '\\' || c < minPrintableChar || c > maxPrintableChar {
			dst = append(dst, `\x`...)
			dst = strconv.AppendUint(dst, uint64(c), hexBase)
		} else {
			dst = append(dst, c)
		}
	}
	return dst
}

// For json escaping, all characters not allowed in JSON strings will be escaped: characters “"” and “\” are escaped as “\"” and “\\”,
// characters with values less than 32 are escaped as “\n”, “\r”, “\t”, “\b”, “\f”, or “\u00XX”.
func escapeJSON(comp string) string {
	for i := range len(comp) {
		if needsEscape(comp[i]) {
			return string(appendEscapeJSON(make([]byte, 0, len(comp)*escapeAllocFactor), []byte(comp)))
		}
	}
	return comp
}

func appendEscapeJSON(dst, s []byte) []byte {
	start := 0
	for i := range s {
		c := s[i]
		if !needsEscape(c) {
			continue
		}
		dst = append(dst, s[start:i]...)
		switch c {
		case '"':
			dst = append(dst, '\\', '"')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\f':
			dst = append(dst, '\\', 'f')
		default:
			dst = append(dst, '\\', 'u', '0', '0', hexChars[c>>4], hexChars[c&0xF])
		}
		start = i + 1
	}
	return append(dst, s[start:]...)
}

func needsEscape(c byte) bool {
	return c == '"' || c == '\\' || c < minPrintableChar
}

var hexChars = []byte("0123456789ABCDEF")
