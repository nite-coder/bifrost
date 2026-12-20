package variable

import (
	"bytes"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/gjson"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/tracer/stats"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/nite-coder/blackbear/pkg/cast"
	"github.com/valyala/bytebufferpool"

	"github.com/nite-coder/bifrost/pkg/timecache"
)

const (
	microsecondsPerSecond = 1e6
)

var (
	reIsVariable    = regexp.MustCompile(`\$\w+(?:[._-]\w+)*`)
	grpcContentType = []byte("application/grpc")
	questionByte    = []byte{byte('?')}
	spaceByte       = []byte{byte(' ')}
	directives      = map[string]struct{}{
		Time:                        {},
		ClientIP:                    {},
		NetworkPeerAddress:          {},
		ServerID:                    {},
		RouteID:                     {},
		Hostname:                    {},
		ServiceID:                   {},
		TraceID:                     {},
		ErrorType:                   {},
		ErrorMessage:                {},
		HTTPRequestSize:             {},
		HTTPResponseSize:            {},
		HTTPStart:                   {},
		HTTPFinish:                  {},
		HTTPRoute:                   {},
		HTTPRequest:                 {},
		HTTPRequestHost:             {},
		HTTPRequestScheme:           {},
		HTTPRequestMethod:           {},
		HTTPRequestPath:             {},
		HTTPRequestQuery:            {},
		HTTPRequestBody:             {},
		HTTPRequestURI:              {},
		HTTPRequestTags:             {},
		HTTPRequestProtocol:         {},
		HTTPResponseStatusCode:      {},
		UpstreamRequest:             {},
		UpstreamID:                  {},
		UpstreamRequestProtocol:     {},
		UpstreamRequestMethod:       {},
		UpstreamRequestHost:         {},
		UpstreamRequestPath:         {},
		UpstreamRequestQuery:        {},
		UpstreamRequestURI:          {},
		UpstreamResponoseStatusCode: {},
		UpstreamDuration:            {},
		HTTPRequestDuration:         {},
		GRPCStatusCode:              {},
		GRPCMessage:                 {},
		Model:                       {},
		ModelID:                     {},
		InputTokens:                 {},
		OutputTokens:                {},
		InputCachedTokens:           {},
		TotalTokens:                 {},
		InputCost:                   {},
		OutputCost:                  {},
		TotalCost:                   {},
	}
)

// Get returns the value of a variable or directive.
func Get(key string, c *app.RequestContext) (val any, found bool) {
	key = strings.TrimSpace(key)

	if key == "" || key[0] != '$' {
		return nil, false
	}

	if strings.HasPrefix(key, "$env.") {
		key = key[5:]

		val := os.Getenv(key)
		return val, true
	}

	if c == nil {
		return nil, false
	}

	if strings.HasPrefix(key, "$var.") {
		key = key[5:]
		return c.Get(key)
	}

	return directive(key, c)
}

// GetString returns the string value of a variable or directive.
func GetString(key string, c *app.RequestContext) string {
	val, found := Get(key, c)
	if !found {
		return ""
	}

	switch key {
	case HTTPStart:
		httpStart := GetTime(HTTPStart, c)
		val, _ := cast.ToString(httpStart.UnixMicro())
		return val
	case HTTPFinish:
		httpFinish := GetTime(HTTPFinish, c)
		val, _ := cast.ToString(httpFinish.UnixMicro())
		return val
	default:
		result, _ := cast.ToString(val)
		return result
	}
}

// GetInt64 returns the int64 value of a variable or directive.
func GetInt64(key string, c *app.RequestContext) int64 {
	val, found := Get(key, c)
	if !found {
		return 0
	}
	result, _ := cast.ToInt64(val)
	return result
}

// GetInt32 returns the int32 value of a variable or directive.
func GetInt32(key string, c *app.RequestContext) int32 {
	val, found := Get(key, c)
	if !found {
		return 0
	}
	result, _ := cast.ToInt32(val)
	return result
}

// GetFloat64 returns the float64 value of a variable or directive.
func GetFloat64(key string, c *app.RequestContext) float64 {
	val, found := Get(key, c)
	if !found {
		return 0
	}
	result, _ := cast.ToFloat64(val)
	return result
}

// GetFloat32 returns the float32 value of a variable or directive.
func GetFloat32(key string, c *app.RequestContext) float32 {
	val, found := Get(key, c)
	if !found {
		return 0
	}
	result, _ := cast.ToFloat32(val)
	return result
}

// GetBool returns the bool value of a variable or directive.
func GetBool(key string, c *app.RequestContext) bool {
	val, found := Get(key, c)
	if !found {
		return false
	}
	result, _ := cast.ToBool(val)
	return result
}

// GetTime returns the time.Time value of a variable or directive.
func GetTime(key string, c *app.RequestContext) time.Time {
	val, found := Get(key, c)
	if !found {
		return time.Time{}
	}
	result, ok := val.(time.Time)
	if !ok {
		return time.Time{}
	}
	return result
}

// IsDirective checks if a key is a known directive.
func IsDirective(key string) bool {
	if strings.HasPrefix(key, "$var.") ||
		strings.HasPrefix(key, "$env.") ||
		strings.HasPrefix(key, "$http.request.header.") ||
		strings.HasPrefix(key, "$http.response.header.") ||
		strings.HasPrefix(key, "$http.request.query.") {
		return true
	}

	if !strings.HasPrefix(key, "$") {
		return false
	}

	if _, found := directives[key]; found {
		return true
	}

	return false
}

var (
	hostnameOnce sync.Once
	hostname     string
)

func directive(key string, c *app.RequestContext) (val any, found bool) {
	switch key {
	case Time:
		now := timecache.Now()
		return now, true
	case ClientIP:
		return c.ClientIP(), true
	case Hostname:
		hostnameOnce.Do(func() {
			if hostname == "" {
				hostname, _ = os.Hostname()
			}
		})
		return hostname, true
	case HTTPRequestHost:
		val, found := c.Get(RequestOrig)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestOriginal)
		if !ok {
			return nil, false
		}

		host := string(info.Host)
		return host, true
	case ServerID:
		val, found := c.Get(RequestOrig)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestOriginal)
		if !ok {
			return nil, false
		}
		return info.ServerID, true
	case NetworkPeerAddress:
		var ip string
		switch addr := c.RemoteAddr().(type) {
		case *net.UDPAddr:
			ip = addr.IP.String()
		case *net.TCPAddr:
			ip = addr.IP.String()
		default:
			return "", false
		}
		return ip, true
	case TraceID:
		return c.GetString(TraceID), true
	case ErrorType:
		return c.GetString(ErrorType), true
	case ErrorMessage:
		return c.GetString(ErrorMessage), true
	case HTTPRequestSize:
		traceInfo := c.GetTraceInfo()
		if traceInfo == nil {
			return nil, false
		}
		httpStats := traceInfo.Stats()
		if httpStats == nil {
			return nil, false
		}
		return httpStats.RecvSize(), true
	case HTTPResponseSize:
		traceInfo := c.GetTraceInfo()
		if traceInfo == nil {
			return nil, false
		}
		httpStats := traceInfo.Stats()
		if httpStats == nil {
			return nil, false
		}
		return httpStats.SendSize(), true
	case HTTPStart:
		traceInfo := c.GetTraceInfo()
		if traceInfo == nil {
			return nil, false
		}
		httpStats := traceInfo.Stats()
		if httpStats == nil {
			return nil, false
		}

		event := httpStats.GetEvent(stats.HTTPStart)
		if event == nil {
			return nil, false
		}

		start := event.Time()
		return start, true
	case HTTPFinish:
		traceInfo := c.GetTraceInfo()
		if traceInfo == nil {
			return timecache.Now(), true
		}
		httpStats := traceInfo.Stats()
		if httpStats == nil {
			return timecache.Now(), true
		}

		event := httpStats.GetEvent(stats.HTTPFinish)
		if event == nil {
			return timecache.Now(), true
		}

		finish := event.Time()
		return finish, true
	case HTTPRequest:
		val, found := c.Get(RequestOrig)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestOriginal)
		if !ok {
			return nil, false
		}

		builder := strings.Builder{}
		_, _ = builder.WriteString(info.Method)
		_, _ = builder.Write(spaceByte)
		_, _ = builder.Write(info.Path)
		if len(info.Query) > 0 {
			_, _ = builder.Write(questionByte)
			_, _ = builder.Write(info.Query)
		}

		_, _ = builder.Write(spaceByte)
		_, _ = builder.WriteString(info.Protocol)
		return builder.String(), true
	case HTTPRoute:
		val, found := c.Get(BifrostRoute)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestRoute)
		if !ok {
			return nil, false
		}
		return info.Route, true
	case HTTPRequestScheme:
		val, found := c.Get(RequestOrig)
		if found {
			info, ok := val.(*RequestOriginal)
			if ok {
				scheme := string(info.Scheme)
				return scheme, true
			}
		}

		scheme := string(c.Request.Scheme())
		return scheme, true

	case HTTPRequestPath:
		var path string

		val, found := c.Get(RequestOrig)
		if found {
			info, ok := val.(*RequestOriginal)
			if ok {
				path = string(info.Path)
			}
		} else {
			path = string(c.Request.Path())
		}

		return path, true
	case HTTPRequestURI:
		val, found := c.Get(RequestOrig)
		if found {
			info, ok := val.(*RequestOriginal)
			if ok {
				builder := strings.Builder{}
				_, _ = builder.Write(info.Path)
				if len(info.Query) > 0 {
					_, _ = builder.Write(questionByte)
					_, _ = builder.Write(info.Query)
				}

				return builder.String(), true
			}
		}

		uri := string(c.Request.RequestURI())
		return uri, true

	case HTTPRequestMethod:
		val, found := c.Get(RequestOrig)
		if found {
			info, ok := val.(*RequestOriginal)
			if ok {
				return info.Method, true
			}
		}

		method := MethodToString(c.Request.Method())
		return method, true
	case HTTPRequestQuery:
		val, found := c.Get(RequestOrig)
		if found {
			info, ok := val.(*RequestOriginal)
			if ok {
				query := string(info.Query)
				return query, true
			}
		}

		query := string(c.Request.QueryString())
		return query, true
	case HTTPRequestBody:
		// if content type is grpc, the $request_body will be ignored
		contentType := c.Request.Header.ContentType()
		if bytes.Equal(contentType, grpcContentType) {
			return "", true
		}

		return string(c.Request.Body()), true
	case HTTPRequestProtocol:
		val, found := c.Get(RequestOrig)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestOriginal)
		if !ok {
			return nil, false
		}
		return info.Protocol, true
	case HTTPRequestTags:
		val, found := c.Get(BifrostRoute)
		if !found {
			return nil, false
		}

		info, ok := val.(*RequestRoute)
		if !ok {
			return nil, false
		}
		return info.Tags, true

	case RouteID:
		val, found := c.Get(BifrostRoute)
		if !found {
			return nil, false
		}
		info, ok := val.(*RequestRoute)
		if !ok {
			return nil, false
		}
		return info.RouteID, true
	case ServiceID:
		val, found := c.Get(BifrostRoute)
		if !found {
			return nil, false
		}

		info, ok := val.(*RequestRoute)
		if !ok {
			return nil, false
		}

		if IsDirective(info.ServiceID) {
			svcID := GetString(info.ServiceID, c)
			return svcID, true
		}

		return info.ServiceID, true
	case UpstreamID:
		upstream := c.GetString(UpstreamID)
		return upstream, true
	case UpstreamRequest:
		buf := bytebufferpool.Get()
		defer bytebufferpool.Put(buf)

		_, _ = buf.Write(c.Request.Method())
		_, _ = buf.Write(spaceByte)

		_, _ = buf.Write(c.Request.Path())
		if len(c.Request.QueryString()) > 0 {
			_, _ = buf.Write(questionByte)
			_, _ = buf.Write(c.Request.QueryString())
		}

		_, _ = buf.Write(spaceByte)
		_, _ = buf.WriteString(c.Request.Header.GetProtocol())

		return buf.String(), true
	case UpstreamRequestURI:
		buf := bytebufferpool.Get()
		defer bytebufferpool.Put(buf)

		_, _ = buf.Write(c.Request.Path())
		if len(c.Request.QueryString()) > 0 {
			_, _ = buf.Write(questionByte)
			_, _ = buf.Write(c.Request.QueryString())
		}

		return buf.String(), true
	case UpstreamRequestProtocol:
		return c.Request.Header.GetProtocol(), true
	case UpstreamRequestMethod:
		method := string(c.Request.Method())
		return method, true
	case UpstreamRequestPath:
		return string(c.Request.Path()), true
	case UpstreamRequestHost:
		addr := c.GetString(UpstreamRequestHost)
		return addr, true
	case UpstreamRequestQuery:
		query := string(c.Request.QueryString())
		return query, true
	case UpstreamResponoseStatusCode:
		status := c.GetInt(UpstreamResponoseStatusCode)
		return status, true
	case UpstreamDuration:
		dur := c.GetDuration(UpstreamDuration)
		mic := dur.Microseconds()
		duration := float64(mic) / microsecondsPerSecond
		responseTime := strconv.FormatFloat(duration, 'f', -1, 64)
		return responseTime, true

	case HTTPRequestDuration:
		traceInfo := c.GetTraceInfo()
		if traceInfo == nil {
			return nil, false
		}
		httpStats := traceInfo.Stats()
		if httpStats == nil {
			return nil, false
		}

		httpStart := httpStats.GetEvent(stats.HTTPStart)
		if httpStart == nil {
			return nil, false
		}

		httpFinish := httpStats.GetEvent(stats.HTTPFinish)
		if httpFinish == nil {
			return nil, false
		}

		start := httpStart.Time()
		finish := httpFinish.Time()
		dur := finish.Sub(start).Microseconds()
		duration := strconv.FormatFloat(float64(dur)/microsecondsPerSecond, 'f', -1, 64)
		return duration, true
	case GRPCStatusCode:
		return c.Get(GRPCStatusCode)
	case GRPCMessage:
		grpcMessage := c.GetString(GRPCMessage)
		return grpcMessage, true
	case Model:
		modelName := c.GetString(Model)
		return modelName, true
	case ModelID:
		modelID := c.GetString(ModelID)
		return modelID, true
	case InputTokens:
		return c.Get(InputTokens)
	case OutputTokens:
		return c.Get(OutputTokens)
	case InputCachedTokens:
		return c.Get(InputCachedTokens)
	case TotalTokens:
		return c.Get(TotalTokens)
	case InputCost:
		return c.Get(InputCost)
	case OutputCost:
		return c.Get(OutputCost)
	case TotalCost:
		return c.Get(TotalCost)
	default:

		if strings.HasPrefix(key, "$http.request.header.") {
			headerKey := key[len("$http.request.header."):]

			if len(headerKey) == 0 {
				return "", false
			}

			headerVal := c.Request.Header.Get(headerKey)
			return headerVal, true
		}

		if strings.HasPrefix(key, "$http.response.header.") {
			headerKey := key[len("$http.response.header."):]

			if len(headerKey) == 0 {
				return "", false
			}

			headerVal := c.Response.Header.Get(headerKey)
			return headerVal, true
		}

		if strings.HasPrefix(key, "$http.request.query.") {
			queryKey := key[len("$http.request.query."):]

			if len(queryKey) == 0 {
				return "", false
			}

			val := c.Query(queryKey)
			return val, true
		}

		if strings.HasPrefix(key, "$http.request.cookie.") {
			cookieKey := key[len("$http.request.cookie."):]

			if len(cookieKey) == 0 {
				return "", false
			}

			val := c.Cookie(cookieKey)
			return string(val), true
		}

		if strings.HasPrefix(key, "$http.request.body.json.") {
			jsonPath := key[len("$http.request.body.json."):]
			if len(jsonPath) == 0 {
				return "", false
			}

			val := gjson.Get(cast.B2S(c.Request.Body()), jsonPath)
			return strings.Clone(val.String()), true
		}

		if strings.HasPrefix(key, "$http.response.body.json.") {
			jsonPath := key[len("$http.response.body.json."):]
			if len(jsonPath) == 0 {
				return "", false
			}

			val := gjson.Get(cast.B2S(c.Response.Body()), jsonPath)
			return strings.Clone(val.String()), true
		}

		return nil, false
	}
}

// ParseDirectives parses directives from a string.
func ParseDirectives(content string) []string {
	variables := reIsVariable.FindAllString(content, -1)
	sortBifrostVariables(variables)
	return variables
}

type byLengthAndContent []string

func (s byLengthAndContent) Len() int {
	return len(s)
}

func (s byLengthAndContent) Swap(i, j int) {
	s[i], s[j] = s[j], s[i]
}

func (s byLengthAndContent) Less(i, j int) bool {
	if len(s[i]) == len(s[j]) {
		return s[i] < s[j]
	}

	return len(s[i]) > len(s[j])
}

func sortBifrostVariables(slice []string) {
	sort.Sort(byLengthAndContent(slice))
}

// MethodToString tries to return consts without allocation.
func MethodToString(m []byte) string {
	if len(m) == 0 {
		return "GET"
	}
	switch m[0] {
	case 'G':
		if string(m) == consts.MethodGet {
			return consts.MethodGet
		}
	case 'P':
		switch string(m) {
		case consts.MethodPost:
			return consts.MethodPost

		case consts.MethodPut:
			return consts.MethodPut

		case consts.MethodPatch:
			return consts.MethodPatch
		}
	case 'H':
		if string(m) == consts.MethodHead {
			return consts.MethodHead
		}
	case 'D':
		if string(m) == consts.MethodDelete {
			return consts.MethodDelete
		}
	default:
	}
	return string(m)
}
