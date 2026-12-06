package protocol

// Tier is a user-facing quality level. Text must stay readable (code, terminals), so the tiers are
// defined by resolution first; 60 fps is an opt-in performance mode, not a first-version tier.
type Tier string

const (
	TierSmooth   Tier = "smooth"   // 720p / 30
	TierStandard Tier = "standard" // 1080p / 30
	TierHigh     Tier = "high"     // 1440p / 30
)

const (
	// DefaultTier is what a session starts with when the phone names none.
	DefaultTier = TierStandard
	// KeyframeIntervalSec is the periodic keyframe cadence; PLI/FIR recovery and SharpenPolicy handle
	// on-demand keyframes, so a long interval avoids periodic 100-250 KB IDR spikes that trip GCC.
	KeyframeIntervalSec = 30
	maxEncodeWidth      = 4096
)

// TierSpec is the encoder target of a Tier.
type TierSpec struct {
	Height      int
	FPS         int
	BitrateKbps int
}

// Specs lists the tiers in ascending quality.
var Specs = map[Tier]TierSpec{
	TierSmooth:   {Height: 720, FPS: 30, BitrateKbps: 2500},
	TierStandard: {Height: 1080, FPS: 30, BitrateKbps: 5000},
	TierHigh:     {Height: 1440, FPS: 30, BitrateKbps: 9000},
}

// FPS60 is the opt-in smooth mode (2026-11-15): an independent 30 | 60 choice beside the resolution tier.
const (
	FPS30 = 30
	FPS60 = 60
)

// ValidFPS reports whether f is a frame rate the phone may ask for (0 = leave it as it is).
func ValidFPS(f int) bool { return f == 0 || f == FPS30 || f == FPS60 }

// WithFPS is the spec at fps (0 or 30 = the tier's own 30). At 60 the encoder gets half as much bitrate again: twice the
// frames in the same bits would only smear text, and the congestion estimate still pulls it down on a weak link.
func (s TierSpec) WithFPS(fps int) TierSpec {
	if fps == FPS60 {
		s.FPS = FPS60
		s.BitrateKbps = s.BitrateKbps * 3 / 2
	}
	return s
}

// Tiers is the stable display order.
var Tiers = []Tier{TierSmooth, TierStandard, TierHigh}

// Valid reports whether t is a known tier.
func (t Tier) Valid() bool { _, ok := Specs[t]; return ok }

// Size is the encoded frame size for display d at this tier: the display's aspect ratio is kept (never
// stretched), the size never exceeds the panel's own pixels (no upscaling), and both sides are even
// (H.264 4:2:0).
func (s TierSpec) Size(d DisplayInfo) (w, h int) {
	pw, ph := d.PixelWidth, d.PixelHeight
	if pw <= 0 || ph <= 0 {
		pw, ph = int(d.Width), int(d.Height)
	}
	if pw <= 0 || ph <= 0 {
		return 0, 0
	}
	h = s.Height
	if ph < h {
		h = ph
	}
	w = int(float64(h)*float64(pw)/float64(ph) + 0.5)
	if w > maxEncodeWidth {
		w = maxEncodeWidth
		h = int(float64(w)*float64(ph)/float64(pw) + 0.5)
	}
	return w &^ 1, h &^ 1
}

// AdaptBitrate turns the link's bandwidth estimate (kbps) into the encoder target for tier t: 85% of what
// the link can carry, never above the tier's own target and never below a floor that keeps text legible.
func AdaptBitrate(t Tier, estimateKbps int) int {
	spec, ok := Specs[t]
	if !ok {
		return estimateKbps
	}
	return AdaptBitrateFor(spec, estimateKbps)
}

// AdaptBitrateFor is AdaptBitrate for a spec already adjusted for the frame rate.
func AdaptBitrateFor(spec TierSpec, estimateKbps int) int {
	floor := spec.BitrateKbps / 5
	if floor < 400 {
		floor = 400
	}
	if floor > spec.BitrateKbps {
		floor = spec.BitrateKbps
	}
	target := estimateKbps * 85 / 100
	if target > spec.BitrateKbps {
		return spec.BitrateKbps
	}
	if target < floor {
		return floor
	}
	return target
}

// AdaptBitrateDirect is AdaptBitrateFor for a link whose selected path is a direct local-network pair: the estimate
// there measures the sender's own bursts rather than the network (2026-11-19: 3–8 Mbps flowed while the estimate sat
// at 1–3), so it may not take the encoder under half of the tier's own target.
func AdaptBitrateDirect(spec TierSpec, estimateKbps int) int {
	target := AdaptBitrateFor(spec, estimateKbps)
	if half := spec.BitrateKbps / 2; target < half {
		return half
	}
	return target
}

// AdaptFPS implements text-first two-stage ABR for 60 fps sessions on constrained non-direct links:
// when bandwidth falls below 60% of the 30 fps tier target, step down 60 -> 30 fps so bits-per-frame
// double and small terminal/code text stays legible; restore 60 fps only once the estimate recovers
// to >= 85% of the 60 fps target (hysteresis prevents oscillation).
func AdaptFPS(t Tier, desiredFPS, currentFPS, estimateKbps int) int {
	if desiredFPS != FPS60 || estimateKbps <= 0 {
		return currentFPS
	}
	base, ok := Specs[t]
	if !ok {
		return currentFPS
	}
	if currentFPS == FPS60 && estimateKbps < base.BitrateKbps*60/100 {
		return FPS30
	}
	spec60 := base.WithFPS(FPS60)
	if currentFPS == FPS30 && estimateKbps >= spec60.BitrateKbps*85/100 {
		return FPS60
	}
	return currentFPS
}

// WorthRetuning reports whether moving the encoder from last to target kbps is a real change (≥10%);
// smaller moves would only churn the rate controller.
func WorthRetuning(last, target int) bool {
	if last <= 0 {
		return true
	}
	d := target - last
	if d < 0 {
		d = -d
	}
	return d*10 >= last
}
