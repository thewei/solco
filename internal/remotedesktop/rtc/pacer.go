package rtc

import "github.com/pion/interceptor/pkg/gcc"

// floorPacer is Pion's leaky-bucket pacer with a rate floor. Without a pacer a whole frame leaves as one burst of
// packets; on a quiet LAN the receiver reads that as a queue building up and the congestion estimate falls to its
// minimum while 3–8 Mbps are flowing fine (2026-11-19: measured on a real session). The pacer spreads a frame over a
// few milliseconds instead. Its rate follows the estimate (1.5×, Pion's own factor) but never goes under `floor`, so a
// collapsed estimate cannot throttle the stream into a growing queue: the encoder's own target, which the session
// keeps in step with the link, is what bounds the average rate.
type floorPacer struct {
	*gcc.LeakyBucketPacer
	floor int // bits per second handed to SetTargetBitrate at the least; the pacer sends at 1.5× that
}

func newFloorPacer(initial, floor int) *floorPacer {
	p := &floorPacer{LeakyBucketPacer: gcc.NewLeakyBucketPacer(max(initial, floor)), floor: floor}
	p.SetTargetBitrate(initial) // the constructor takes the rate raw; this applies Pion's 1.5× and the floor
	return p
}

// SetTargetBitrate is called by the estimator whenever its estimate moves.
func (p *floorPacer) SetTargetBitrate(rate int) {
	p.LeakyBucketPacer.SetTargetBitrate(max(rate, p.floor))
}
