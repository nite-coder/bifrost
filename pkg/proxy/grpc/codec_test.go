package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRawCodec_MarshalOwnsSlice(t *testing.T) {
	t.Parallel()

	codec := &rawCodec{}
	input := []byte("aaaa")

	got, err := codec.Marshal(input)
	require.NoError(t, err)

	// Mutate the caller's slice after Marshal returns.
	copy(input, "bbbb")

	assert.Equal(t, []byte("aaaa"), got)
}
