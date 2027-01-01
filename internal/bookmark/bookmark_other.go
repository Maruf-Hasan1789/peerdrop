//go:build !darwin

// Package bookmark is only used by the Mac App Store version.
package bookmark

import "errors"

func InSandbox() bool { return false }

func Create(string) ([]byte, error) { return nil, errors.ErrUnsupported }

func Open([]byte) (string, error) { return "", errors.ErrUnsupported }
