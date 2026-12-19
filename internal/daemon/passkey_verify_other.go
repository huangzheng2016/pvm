//go:build !windows && !darwin && !linux

package daemon

import (
	"context"
	"errors"

	"github.com/huangzheng2016/pvm/internal/fido2"
)

func hostVerifyPasskey(context.Context, fido2.VerifyRequest) (bool, error) {
	return false, errors.New("host passkey verification is unsupported on this platform")
}
