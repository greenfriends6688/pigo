//go:build !unix

package mcp

import "pigo/internal/procutil"

var killProcessGroup = procutil.KillProcessGroup
