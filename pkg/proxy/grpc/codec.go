package grpc

import (
	"bytes"
	"fmt"
)

type rawCodec struct{}

func (c *rawCodec) Marshal(v any) ([]byte, error) {
	data, ok := v.([]byte)
	if !ok {
		return nil, fmt.Errorf("rawCodec.Marshal: unsupported type: %T", v)
	}
	// Clone because grpc-go's v0/v1 codec bridge wraps the returned slice without copying.
	return bytes.Clone(data), nil
}

func (c *rawCodec) Unmarshal(data []byte, v any) error {
	switch dst := v.(type) {
	case *[]byte:
		*dst = data
	case []byte:
		copy(dst, data)
	default:
		return fmt.Errorf("rawCodec.Unmarshal: unsupported type: %T", v)
	}

	return nil
}

func (c *rawCodec) Name() string {
	return "raw"
}
