//go:build !windows

package instance

import "context"

// removeWindowsExtras is a no-op on non-Windows platforms.
func (c *runContext) removeWindowsExtras(ctx context.Context, inst *Instance) {}
