//go:build !linux && !darwin

package androidmcp

import (
	"context"
	"errors"
	"io"
)

type hostExecutor struct{}

func (hostExecutor) LookPath(string) (string, error) {
	return "", errors.ErrUnsupported
}

func (hostExecutor) Output(context.Context, Command) ([]byte, error) {
	return nil, errors.ErrUnsupported
}

func (hostExecutor) Start(context.Context, Command) (io.ReadWriteCloser, error) {
	return nil, errors.ErrUnsupported
}
