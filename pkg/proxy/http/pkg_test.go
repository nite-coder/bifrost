package http

import (
	"testing"

	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/stretchr/testify/assert"
)

func TestJoinURLPath_OwnsResult(t *testing.T) {
	t.Parallel()

	const (
		target     = "http://127.0.0.1:8080"
		firstPath  = "/api/v1/market/index-price?symbol=HYPE_USDT"
		secondPath = "/api/v1/trade/orders-pend?symbol=USDC_USDT_"
		wantFirst  = target + firstPath
	)

	req1 := protocol.AcquireRequest()
	defer protocol.ReleaseRequest(req1)
	req1.SetRequestURI(firstPath)

	req2 := protocol.AcquireRequest()
	defer protocol.ReleaseRequest(req2)
	req2.SetRequestURI(secondPath)

	for range 100 {
		first := JoinURLPath(req1, target)
		_ = JoinURLPath(req2, target)
		assert.Equal(t, wantFirst, string(first))
	}
}
