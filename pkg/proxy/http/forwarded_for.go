package http

import (
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/valyala/bytebufferpool"
)

const headerForwardedFor = "X-Forwarded-For"

func appendForwardedFor(header *protocol.RequestHeader, peerIP string) {
	lines := header.PeekAll(headerForwardedFor)

	switch {
	case len(lines) == 0 || len(lines) == 1 && lines[0] == nil:
		header.Set(headerForwardedFor, peerIP)
	case len(lines) == 1 && len(lines[0]) == 0:
		return
	default:
		buf := bytebufferpool.Get()
		defer bytebufferpool.Put(buf)
		for _, line := range lines {
			_, _ = buf.Write(line)
			_, _ = buf.WriteString(", ")
		}
		_, _ = buf.WriteString(peerIP)
		forwardedFor := buf.String()
		if len(lines) > 1 {
			header.Del(headerForwardedFor)
		}
		header.Set(headerForwardedFor, forwardedFor)
	}
}
