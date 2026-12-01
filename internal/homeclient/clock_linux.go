package homeclient

import "golang.org/x/sys/unix"

// SystemClock reads CLOCK_BOOTTIME, the clock the home's records and views are
// stamped with.
type SystemClock struct{}

// BoottimeNS returns CLOCK_BOOTTIME in nanoseconds, or 0 when the kernel does
// not answer. A 0 does not make a record look expired (no record is issued
// before boot); starts stay refused only because every witness view is then
// sent after now, witness-stale.
func (SystemClock) BoottimeNS() uint64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil || ts.Sec < 0 || ts.Nsec < 0 {
		return 0
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec)
}
