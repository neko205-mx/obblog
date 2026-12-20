//go:build !linux

package pluginrpc

// Process resource limits are only applied on Linux. The call timeout, response
// size limits and process-group cleanup still bound other platforms.
func applyProcessLimits(pid int, limits Limits) error { return nil }
