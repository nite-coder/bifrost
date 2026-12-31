package http

import (
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/valyala/bytebufferpool"
)

const headerForwardedFor = "X-Forwarded-For"

func appendForwardedFor(header *protocol.RequestHeader, peerIP string) {
	lines := header.PeekAll(headerForwardedFor)

	var onlyLine []byte
	if len(lines) == 1 {
		onlyLine = lines[0]
	}
	isSingleEmptyLine := onlyLine != nil && len(onlyLine) == 0
	if isSingleEmptyLine {
		return
	}

	hasSeveralLines := len(lines) > 1
	forwardedFor := peerIP
	if hasSeveralLines || len(onlyLine) > 0 {
		buf := bytebufferpool.Get()
		defer bytebufferpool.Put(buf)
		for _, line := range lines {
			_, _ = buf.Write(line)
			_, _ = buf.WriteString(", ")
		}
		_, _ = buf.WriteString(peerIP)
		forwardedFor = buf.String()
	}
	if hasSeveralLines {
		header.Del(headerForwardedFor)
	}
	header.Set(headerForwardedFor, forwardedFor)
}
