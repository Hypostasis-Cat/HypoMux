//go:build !windows

package services

func subscribeBindingChanges() (<-chan struct{}, func()) { return nil, func() {} }
