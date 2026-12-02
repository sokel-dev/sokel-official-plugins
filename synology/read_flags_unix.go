//go:build unix

package main

import (
	"os"
	"syscall"
)

// An opened FIFO must not block before readFile can check its type.
const readOnlyFlags = os.O_RDONLY | syscall.O_NONBLOCK
