//go:build !unix

package main

import "os"

const readOnlyFlags = os.O_RDONLY
