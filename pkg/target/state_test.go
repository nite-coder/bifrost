package target_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/nite-coder/bifrost/pkg/target"
)

func TestState_IsAvailable_NoMaxFails(t *testing.T) {
	s := target.NewState(0, time.Second)
	assert.True(t, s.IsAvailable())
	s.RecordFailure()
	assert.True(t, s.IsAvailable(), "no max fails means always available")
}

func TestState_FailThenRecover(t *testing.T) {
	s := target.NewState(2, 50*time.Millisecond)
	assert.True(t, s.IsAvailable())

	s.RecordFailure()
	assert.True(t, s.IsAvailable(), "one failure < maxFails=2")

	s.RecordFailure()
	assert.False(t, s.IsAvailable(), "two failures >= maxFails=2")

	assert.Eventually(t, func() bool {
		return s.IsAvailable()
	}, 200*time.Millisecond, 10*time.Millisecond, "should recover after failTimeout")
}

func TestState_ActiveHealthyAndFailOpen(t *testing.T) {
	t.Run("nil failOpen flag leaves passive behavior unchanged", func(t *testing.T) {
		s := target.NewState(0, time.Second)
		assert.True(t, s.IsActiveHealthy())
		assert.True(t, s.IsAvailable())

		s.SetActiveHealthy(false)
		assert.False(t, s.IsActiveHealthy())
		assert.True(t, s.IsAvailable(), "nil failOpen means active check is disabled")
	})

	t.Run("active unhealthy and failOpen toggle with maxFails zero", func(t *testing.T) {
		s := target.NewState(0, time.Second)
		var failOpen atomic.Bool
		s.SetFailOpenFlag(&failOpen)

		assert.True(t, s.IsAvailable())

		s.SetActiveHealthy(false)
		assert.False(t, s.IsAvailable(), "unhealthy without failOpen should be unavailable")

		failOpen.Store(true)
		assert.True(t, s.IsAvailable(), "failOpen should make endpoint available")

		failOpen.Store(false)
		assert.False(t, s.IsAvailable())

		s.SetActiveHealthy(true)
		assert.True(t, s.IsAvailable())
	})

	t.Run("failOpen still respects passive failures", func(t *testing.T) {
		const (
			maxFails    = 2
			failTimeout = time.Second
		)
		s := target.NewState(maxFails, failTimeout)
		var failOpen atomic.Bool
		failOpen.Store(true)
		s.SetFailOpenFlag(&failOpen)
		s.SetActiveHealthy(false)

		assert.True(t, s.IsAvailable())

		s.RecordFailure()
		assert.True(t, s.IsAvailable())

		s.RecordFailure()
		assert.False(t, s.IsAvailable(), "passive failures still mark endpoint unavailable during failOpen")
	})
}
