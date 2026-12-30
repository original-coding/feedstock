//go:build windows

package heartbeat

import (
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func diskStats(dir string) (int64, int64) {
	path, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0
	}
	var freeAvailable, total, totalFree uint64
	result, _, _ := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&freeAvailable)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if result == 0 {
		return 0, 0
	}
	if total > uint64(^uint64(0)>>1) {
		total = uint64(^uint64(0) >> 1)
	}
	used := uint64(0)
	if total > freeAvailable {
		used = total - freeAvailable
	}
	return int64(total), int64(used)
}
