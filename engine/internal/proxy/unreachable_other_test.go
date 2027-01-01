//go:build !windows

package proxy

import "syscall"

const unreachableHost = syscall.EHOSTUNREACH
