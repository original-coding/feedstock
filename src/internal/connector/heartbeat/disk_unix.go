//go:build !windows

package heartbeat

import "syscall"

func diskStats(dir string) (int64, int64) {
	var stats syscall.Statfs_t
	if err := syscall.Statfs(dir, &stats); err != nil {
		return 0, 0
	}
	blockSize := int64(stats.Bsize)
	capacity := int64(stats.Blocks) * blockSize
	used := int64(stats.Blocks-stats.Bfree) * blockSize
	if capacity < 0 {
		capacity = 0
	}
	if used < 0 {
		used = 0
	}
	if used > capacity {
		used = capacity
	}
	return capacity, used
}
