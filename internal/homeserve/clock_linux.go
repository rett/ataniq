package homeserve

import (
	"golang.org/x/sys/unix"

	"ataniq/internal/enrollment"
)

// kernelClock reads the kernel's clocks.
type kernelClock struct{}

// KernelClock is the clock of a home that runs on the host: CLOCK_BOOTTIME and
// CLOCK_REALTIME, in nanoseconds. A clock that cannot be read reads 0, which
// no witness view is fresh at.
func KernelClock() enrollment.Clock { return kernelClock{} }

func (kernelClock) Boottime() uint64 { return clockNS(unix.CLOCK_BOOTTIME) }
func (kernelClock) Realtime() uint64 { return clockNS(unix.CLOCK_REALTIME) }

func clockNS(id int32) uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(id, &ts); err != nil || ts.Sec < 0 || ts.Nsec < 0 {
		return 0
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec)
}
