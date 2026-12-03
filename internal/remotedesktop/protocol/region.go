package protocol

import "math"

// Region capture (2026-12-03): zoomed in, the phone asks for the block of the picture it shows and the Mac captures just
// that block from the native pixels, so the sharpness the phone sees is real instead of stretched. Coordinates are 0…1
// of the full capture area (the display, or the window's source rectangle) — the same space the phone's taps use, so
// the input path never needs to know a region is active.

// TypeRegionSet is the phone's `view.region`: the block it wants captured, or none (`region` null/absent) for the whole
// picture. Only sent to a Mac that lists `capabilities.region`.
const TypeRegionSet = "view.region"

// Limits of a region. The sides may not fall below MinRegionSide (a block that small is a loupe, not a view) and the
// phone's own snapping keeps requests coarse so the encoder is not rebuilt on every pinch frame.
const MinRegionSide = 0.1

// Region is a block of the full capture area, 0…1.
type Region struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Valid reports whether r is a finite block inside the unit square with sides of at least MinRegionSide.
func (r Region) Valid() bool {
	for _, v := range [...]float64{r.X, r.Y, r.W, r.H} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	const eps = 1e-6
	return r.W >= MinRegionSide-eps && r.H >= MinRegionSide-eps &&
		r.X >= -eps && r.Y >= -eps && r.X+r.W <= 1+eps && r.Y+r.H <= 1+eps
}

// Normalize clamps r into the unit square (rounding noise from the phone's maths) and reports whether it is still a
// real sub-block: a region that covers (nearly) everything is the whole picture, which the session treats as "none".
func (r Region) Normalize() (Region, bool) {
	clamp := func(v float64) float64 { return math.Min(1, math.Max(0, v)) }
	x, y := clamp(r.X), clamp(r.Y)
	w, h := math.Min(r.W, 1-x), math.Min(r.H, 1-y)
	out := Region{X: x, Y: y, W: w, H: h}
	return out, !(out.X <= 0.001 && out.Y <= 0.001 && out.W >= 0.999 && out.H >= 0.999)
}

// Equal reports whether two regions are the same block to within what the phone's snapping can tell apart.
func (r Region) Equal(o Region) bool {
	const eps = 1e-4
	return math.Abs(r.X-o.X) < eps && math.Abs(r.Y-o.Y) < eps && math.Abs(r.W-o.W) < eps && math.Abs(r.H-o.H) < eps
}

// RegionSet is `view.region`; a null or absent Region means the whole picture again. Native asks for the whole picture
// at the display's own pixels instead (Region is then ignored): zoomed in on a fast link, one big frame beats a block
// that has to be re-aimed on every pan, because a pan then needs nothing from the Mac at all.
type RegionSet struct {
	Type   string  `json:"type"`
	Region *Region `json:"region,omitempty"`
	Native bool    `json:"native,omitempty"`
}

// The native frame's ceiling: H.264 level 5.1 carries 4096x2304 at 30 fps, which phones' hardware decoders take.
const (
	NativeMaxPixels      = 4096 * 2304
	NativeMaxBitrateKbps = 24000
)

// NativeSize is the encoded frame size of the whole picture of display d at its own pixels, scaled down uniformly only
// when it passes the encoder's side limit or NativeMaxPixels; each side even. Zero means d is unknown.
func NativeSize(d DisplayInfo) (w, h int) {
	pw, ph := d.PixelWidth, d.PixelHeight
	if pw <= 0 || ph <= 0 {
		pw, ph = int(d.Width), int(d.Height)
	}
	if pw <= 0 || ph <= 0 {
		return 0, 0
	}
	k := math.Min(1, math.Sqrt(float64(NativeMaxPixels)/(float64(pw)*float64(ph))))
	k = math.Min(k, math.Min(maxEncodeWidth/float64(pw), maxEncodeWidth/float64(ph)))
	w, h = int(float64(pw)*k+0.5)&^1, int(float64(ph)*k+0.5)&^1
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}

// Native is the spec of a native-size capture of display d: the frame rate stays at 30 (the decoder's level, and a still
// desktop gains nothing from more), and the bitrate grows with the frame's area, never below the tier's own and never above
// NativeMaxBitrateKbps. The congestion estimate still pulls it down on a weak link.
func (s TierSpec) Native(d DisplayInfo) TierSpec {
	s.FPS = FPS30
	nw, nh := NativeSize(d)
	fw, fh := s.Size(d)
	if nw <= 0 || fw <= 0 || fh <= 0 {
		return s
	}
	kbps := int(float64(s.BitrateKbps) * float64(nw*nh) / float64(fw*fh))
	if kbps > NativeMaxBitrateKbps {
		kbps = NativeMaxBitrateKbps
	}
	if kbps > s.BitrateKbps {
		s.BitrateKbps = kbps
	}
	return s
}

// RegionSize is the encoded frame size for block r of display d at this tier: the block's own pixels, scaled down
// uniformly until they fit the pixel budget of the tier's full frame (same area, so the same bitrate buys the same
// quality per pixel), never scaled up, each side even (H.264 4:2:0) and within the encoder's width limit. A zero size
// means d is unknown.
func (s TierSpec) RegionSize(d DisplayInfo, r Region) (w, h int) {
	pw, ph := d.PixelWidth, d.PixelHeight
	if pw <= 0 || ph <= 0 {
		pw, ph = int(d.Width), int(d.Height)
	}
	fw, fh := s.Size(d)
	if pw <= 0 || ph <= 0 || fw <= 0 || fh <= 0 {
		return 0, 0
	}
	rw, rh := r.W*float64(pw), r.H*float64(ph)
	if rw < 2 || rh < 2 {
		return 0, 0
	}
	k := math.Min(1, math.Sqrt(float64(fw*fh)/(rw*rh)))
	if rw*k > maxEncodeWidth {
		k = maxEncodeWidth / rw
	}
	if rh*k > maxEncodeWidth { // the same ceiling for a tall block: hardware encoders limit both sides
		k = maxEncodeWidth / rh
	}
	w, h = int(rw*k+0.5), int(rh*k+0.5)
	w &^= 1
	h &^= 1
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}
