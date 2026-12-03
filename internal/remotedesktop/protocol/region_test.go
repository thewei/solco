package protocol

import (
	"math"
	"testing"
)

func TestRegionValid(t *testing.T) {
	good := []Region{{0, 0, 1, 1}, {0.25, 0.25, 0.5, 0.5}, {0.9, 0.9, 0.1, 0.1}, {0.55, 0.05, 0.25, 0.9}}
	for _, r := range good {
		if !r.Valid() {
			t.Errorf("%+v should be valid", r)
		}
	}
	bad := []Region{{0, 0, 0.05, 0.5}, {0.5, 0, 0.6, 1}, {-0.1, 0, 0.5, 0.5}, {0, 0.95, 0.5, 0.2}, {math.NaN(), 0, 0.5, 0.5}, {0, 0, math.Inf(1), 0.5}}
	for _, r := range bad {
		if r.Valid() {
			t.Errorf("%+v should be refused", r)
		}
	}
}

func TestRegionNormalizeTreatsAnAlmostFullBlockAsNone(t *testing.T) {
	if _, real := (Region{0, 0, 1, 1}).Normalize(); real {
		t.Error("the whole picture is not a region")
	}
	if _, real := (Region{0.0004, 0, 0.9999, 1}).Normalize(); real {
		t.Error("rounding noise around the whole picture is not a region")
	}
	r, real := Region{0.3, 0.2, 0.5, 0.6}.Normalize()
	if !real || r != (Region{0.3, 0.2, 0.5, 0.6}) {
		t.Errorf("a real block must pass through: %+v %v", r, real)
	}
	r, _ = Region{0.8, 0.8, 0.3, 0.3}.Normalize()
	if r.X+r.W > 1 || r.Y+r.H > 1 {
		t.Errorf("clamped block must stay inside the square: %+v", r)
	}
}

func TestRegionSizeKeepsTheBlocksPixelAspectWithinTheTierBudget(t *testing.T) {
	// a 3600×2338 Retina panel (1800×1169 pt), Standard tier = 1662×1080 (1.8 MP)
	d := DisplayInfo{Width: 1800, Height: 1169, PixelWidth: 3600, PixelHeight: 2338, Scale: 2}
	spec := Specs[TierStandard]
	fw, fh := spec.Size(d)

	// half the picture each way: 1800×1169 native pixels = 2.1 MP, a touch over the budget → scaled down to it
	w, h := spec.RegionSize(d, Region{0.25, 0.25, 0.5, 0.5})
	if w*h > fw*fh+fw+fh {
		t.Errorf("region frame %dx%d is over the budget %dx%d", w, h, fw, fh)
	}
	if w <= fw/2 {
		t.Errorf("a half-size block must keep far more pixels per screen point than the full frame: %dx%d vs %dx%d", w, h, fw, fh)
	}
	if math.Abs(float64(w)/float64(h)-3600.0*0.5/(2338.0*0.5)) > 0.01 {
		t.Errorf("the frame must keep the block's pixel aspect: %dx%d", w, h)
	}

	// a small block is never scaled up past its native pixels
	w, h = spec.RegionSize(d, Region{0.1, 0.1, 0.2, 0.2})
	if w != 720 || h != 468 {
		t.Errorf("a block under the budget is its native size: got %dx%d want 720x468", w, h)
	}

	// even sides
	for _, r := range []Region{{0, 0, 0.333, 0.333}, {0.1, 0.2, 0.37, 0.61}, {0.5, 0, 0.5, 1}} {
		w, h = spec.RegionSize(d, r)
		if w%2 != 0 || h%2 != 0 || w == 0 || h == 0 {
			t.Errorf("%+v: odd or zero size %dx%d", r, w, h)
		}
	}
}

func TestRegionSizeRespectsTheEncoderCeilingOnTallBlocks(t *testing.T) {
	d := DisplayInfo{Width: 1800, Height: 6000, PixelWidth: 3600, PixelHeight: 12000, Scale: 2}
	w, h := Specs[TierHigh].RegionSize(d, Region{0, 0, 0.2, 1})
	if w > maxEncodeWidth || h > maxEncodeWidth {
		t.Errorf("%dx%d is past the encoder ceiling", w, h)
	}
}

func TestRegionSizeIsZeroForAnUnknownDisplay(t *testing.T) {
	if w, h := Specs[TierStandard].RegionSize(DisplayInfo{}, Region{0, 0, 0.5, 0.5}); w != 0 || h != 0 {
		t.Errorf("got %dx%d", w, h)
	}
}

func TestRegionSetDecodes(t *testing.T) {
	msg, err := Decode([]byte(`{"type":"view.region","region":{"x":0.1,"y":0.2,"w":0.5,"h":0.4}}`))
	if err != nil {
		t.Fatal(err)
	}
	rs, ok := msg.(*RegionSet)
	if !ok || rs.Region == nil || *rs.Region != (Region{0.1, 0.2, 0.5, 0.4}) {
		t.Fatalf("got %#v", msg)
	}
	for _, none := range []string{`{"type":"view.region"}`, `{"type":"view.region","region":null}`} {
		msg, err = Decode([]byte(none))
		if rs, ok := msg.(*RegionSet); err != nil || !ok || rs.Region != nil {
			t.Fatalf("%s: got %#v %v", none, msg, err)
		}
	}
	for _, bad := range []string{
		`{"type":"view.region","region":{"x":0.8,"y":0,"w":0.5,"h":0.5}}`,
		`{"type":"view.region","region":{"x":0,"y":0,"w":0.01,"h":0.5}}`,
		`{"type":"view.region","region":"all"}`,
	} {
		if _, err := Decode([]byte(bad)); CodeOf(err) != CodeBadRequest {
			t.Fatalf("%s should be bad_request, got %v", bad, err)
		}
	}
}
