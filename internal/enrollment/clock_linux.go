package enrollment

import "golang.org/x/sys/unix"

// The kernel clocks of a store that was given no Clock.

func kernelBoottime() uint64 { return clockNS(unix.CLOCK_BOOTTIME) }
func kernelRealtime() uint64 { return clockNS(unix.CLOCK_REALTIME) }

func clockNS(id int32) uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(id, &ts); err != nil || ts.Sec < 0 || ts.Nsec < 0 {
		return 0
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec)
}
