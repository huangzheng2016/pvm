//go:build !linux

package gateway

import (
	"context"
	"errors"
)

// RunNodeTest runs only in the Linux gateway.
func RunNodeTest(context.Context, string, string, []int, bool, int) ([]NodeTest, error) {
	return nil, errors.New("the Mihomo node test runs in the Linux gateway")
}
