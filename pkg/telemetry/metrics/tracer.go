package metrics

import (
	"context"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/nite-coder/blackbear/pkg/cast"
	prom "github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"

	"github.com/nite-coder/bifrost/pkg/variable"
)

const (
	labelServerID       = "server_id"
	labelMethod         = "method"
	labelPath           = "path"
	labelRouteID        = "route_id"
	labelServiceID      = "service_id"
	labelStatusCode     = "status_code"
	labelGRPCStatusCode = "grpc_status_code"
	unknownLabelValue   = "unknown"
	maxCachedStatusCode = 600
)

var statusCodeStrings [maxCachedStatusCode]string

func init() {
	for i := range statusCodeStrings {
		statusCodeStrings[i] = strconv.Itoa(i)
	}
}

func formatStatusCode(code int) string {
	if code >= 0 && code < len(statusCodeStrings) {
		return statusCodeStrings[code]
	}
	return strconv.Itoa(code)
}

type requestLabels struct {
	rawServerID    string
	serverID       string
	routeID        string
	serviceID      string
	method         string
	path           string
	statusCode     string
	grpcStatusCode string
}

// readRequestLabels reads all metric label values once per request without
// building a prom.Labels map. Values that may alias Hertz request buffers are
// copied into owned strings; immutable config/const strings are reused as-is.
func readRequestLabels(c *app.RequestContext) requestLabels {
	var out requestLabels

	var orig *variable.RequestOriginal
	if val, found := c.Get(variable.RequestOrig); found {
		orig, _ = val.(*variable.RequestOriginal)
	}
	if orig != nil {
		out.rawServerID = orig.ServerID
		out.method = orig.Method
	}
	out.serverID = defaultValIfEmpty(out.rawServerID, unknownLabelValue)

	var route *variable.RequestRoute
	if val, found := c.Get(variable.BifrostRoute); found {
		route, _ = val.(*variable.RequestRoute)
	}
	if route != nil {
		out.routeID = defaultValIfEmpty(route.RouteID, unknownLabelValue)
		if variable.IsDirective(route.ServiceID) {
			out.serviceID = defaultValIfEmpty(strings.Clone(variable.GetString(route.ServiceID, c)), unknownLabelValue)
		} else {
			out.serviceID = defaultValIfEmpty(route.ServiceID, unknownLabelValue)
		}
		out.path = route.Route
	} else {
		out.routeID = unknownLabelValue
		out.serviceID = unknownLabelValue
	}

	if out.method == "" {
		if m := c.Method(); len(m) == 0 {
			out.method = unknownLabelValue
		} else {
			out.method = variable.MethodToString(m)
		}
	}

	if out.path == "" {
		if orig != nil && len(orig.Path) > 0 {
			out.path = string(orig.Path)
		} else if p := c.Request.Path(); len(p) > 0 {
			out.path = string(p)
		} else {
			out.path = unknownLabelValue
		}
	}

	out.statusCode = formatStatusCode(c.Response.Header.StatusCode())

	if val, found := c.Get(variable.GRPCStatusCode); found {
		if code, ok := val.(codes.Code); ok {
			out.grpcStatusCode = code.String()
		} else {
			s, _ := cast.ToString(val)
			out.grpcStatusCode = strings.Clone(s)
		}
	}

	return out
}

type serverTracer struct {
	httpServerRequestBodySize  *prom.CounterVec
	httpServerResponseBodySize *prom.CounterVec
	httpServerRequests         *prom.CounterVec
	httpServerActiveRequests   prom.Gauge
	httpServerRequestDuration  *prom.HistogramVec
	httpBifrostRequestDuration *prom.HistogramVec
}

// Start record the beginning of server handling request from client.
func (s *serverTracer) Start(ctx context.Context, _ *app.RequestContext) context.Context {
	s.httpServerActiveRequests.Inc()
	return ctx
}

// Finish record the ending of server handling request from client.
func (s *serverTracer) Finish(_ context.Context, c *app.RequestContext) {
	if c.GetTraceInfo().Stats().Level() == stats.LevelDisabled {
		return
	}

	info := c.GetTraceInfo().Stats()

	httpStart := info.GetEvent(stats.HTTPStart)
	httpFinish := info.GetEvent(stats.HTTPFinish)
	if httpFinish == nil || httpStart == nil {
		return
	}

	s.httpServerActiveRequests.Dec()

	labels := readRequestLabels(c)

	reqDuration := httpFinish.Time().Sub(httpStart.Time())
	_ = counterAddLabels(
		s.httpServerRequests,
		1,
		labels.method,
		labels.path,
		labels.statusCode,
		labels.grpcStatusCode,
		labels.serverID,
		labels.routeID,
		labels.serviceID,
	)
	_ = histogramObserveLabels(
		s.httpServerRequestDuration,
		reqDuration,
		labels.method,
		labels.path,
		labels.statusCode,
		labels.serverID,
		labels.routeID,
		labels.serviceID,
	)

	upstreamDuration := c.GetDuration(variable.UpstreamDuration)

	bifrostDuration := reqDuration - upstreamDuration
	_ = histogramObserveLabels(
		s.httpBifrostRequestDuration,
		bifrostDuration,
		labels.method,
		labels.path,
		labels.statusCode,
		labels.serverID,
		labels.routeID,
		labels.serviceID,
	)

	requestSize := info.RecvSize()
	responseSize := info.SendSize()

	_ = counterAddLabels(s.httpServerRequestBodySize, requestSize, labels.rawServerID)
	_ = counterAddLabels(s.httpServerResponseBodySize, responseSize, labels.rawServerID)
}

// NewTracer provides tracer for server access, addr and path is the scrape_configs for prometheus server.
func NewTracer(opts ...Option) tracer.Tracer {
	cfg := defaultConfig()

	for _, opts := range opts {
		opts.apply(cfg)
	}

	httpServerRequestBodySize := prom.NewCounterVec(
		prom.CounterOpts{
			Name: "http_server_request_body_size_total",
			Help: "Size of HTTP server request bodies.",
		},
		[]string{labelServerID},
	)
	prom.MustRegister(httpServerRequestBodySize)

	httpServerResponseBodySize := prom.NewCounterVec(
		prom.CounterOpts{
			Name: "http_server_response_body_size_total",
			Help: "Size of HTTP server response bodies.",
		},
		[]string{labelServerID},
	)
	prom.MustRegister(httpServerResponseBodySize)

	httpServerRequests := prom.NewCounterVec(
		prom.CounterOpts{
			Name: "http_server_requests_total",
			Help: "Total number of HTTPs completed by the server, regardless of success or failure",
		},
		[]string{
			labelMethod,
			labelPath,
			labelStatusCode,
			labelGRPCStatusCode,
			labelServerID,
			labelRouteID,
			labelServiceID,
		},
	)
	prom.MustRegister(httpServerRequests)

	httpServerActiveRequests := prom.NewGauge(
		prom.GaugeOpts{
			Name: "http_server_active_requests",
			Help: "Number of active HTTP server requests",
		},
	)

	prom.MustRegister(httpServerActiveRequests)

	httpServerRequestDuration := prom.NewHistogramVec(
		prom.HistogramOpts{
			Name:    "http_server_request_duration",
			Help:    "Duration of HTTP server requests. (seconds)",
			Buckets: cfg.buckets,
		},
		[]string{labelMethod, labelPath, labelStatusCode, labelServerID, labelRouteID, labelServiceID},
	)
	prom.MustRegister(httpServerRequestDuration)

	httpBifrostRequestDuration := prom.NewHistogramVec(
		prom.HistogramOpts{
			Name:    "http_bifrost_request_duration",
			Help:    "Duration of HTTP requests handled by bifrost. (seconds)",
			Buckets: cfg.buckets,
		},
		[]string{labelMethod, labelPath, labelStatusCode, labelServerID, labelRouteID, labelServiceID},
	)
	prom.MustRegister(httpBifrostRequestDuration)

	InitAI(cfg.buckets, cfg.aiTPSBuckets)

	// TODO: add total connections

	return &serverTracer{
		httpServerRequestBodySize:  httpServerRequestBodySize,
		httpServerResponseBodySize: httpServerResponseBodySize,
		httpServerRequests:         httpServerRequests,
		httpServerActiveRequests:   httpServerActiveRequests,
		httpServerRequestDuration:  httpServerRequestDuration,
		httpBifrostRequestDuration: httpBifrostRequestDuration,
	}
}

func defaultValIfEmpty(val, def string) string {
	if val == "" {
		return def
	}
	return val
}
