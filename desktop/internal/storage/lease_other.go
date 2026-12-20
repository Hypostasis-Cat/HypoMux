//go:build !windows

package storage

import "errors"

func Claim() (func(), error) { return nil, errors.New("后台仅支持 Windows") }
