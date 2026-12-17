package main

import (
	"syscall"
	"time"
	"unsafe"
)

var memoryInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// usage is the CPU time a process has used so far and the memory it holds now, in MB.
func usage(pid int) (time.Duration, float64, error) {
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return 0, 0, err
	}
	defer syscall.CloseHandle(h)
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, 0, err
	}
	ticks := func(f syscall.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	var m struct {
		cb, faults                                   uint32
		peakSet, set, a, b, c, d, pagefile, peakPage uintptr
	}
	m.cb = uint32(unsafe.Sizeof(m))
	if ok, _, err := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); ok == 0 {
		return 0, 0, err
	}
	return time.Duration((ticks(kernel) + ticks(user)) * 100), float64(m.set) / (1 << 20), nil
}
