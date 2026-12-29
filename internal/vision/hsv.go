package vision

import "math"

// RGBToHSV converts 8-bit RGB to OpenCV-compatible HSV (H in [0..180], S in [0..255], V in [0..255]).
func RGBToHSV(r, g, b uint8) (uint8, uint8, uint8) {
	rf, gf, bf := float64(r), float64(g), float64(b)
	cMax := max(rf, gf, bf)
	cMin := min(rf, gf, bf)
	delta := cMax - cMin

	var h float64
	if delta > 0 {
		switch cMax {
		case rf:
			h = 30.0 * math.Mod((gf-bf)/delta+6.0, 6.0)
		case gf:
			h = 30.0 * ((bf-rf)/delta + 2.0)
		default:
			h = 30.0 * ((rf-gf)/delta + 4.0)
		}
	}
	var s float64
	if cMax > 0 {
		s = (delta / cMax) * 255.0
	}
	return uint8(math.Round(h)), uint8(math.Round(s)), uint8(math.Round(cMax))
}

// CorrelateHist returns the Pearson correlation [-1..1] between two normalized 18x8 histograms.
func CorrelateHist(a, b [144]float32) float64 {
	var dot float32
	for i := range 144 {
		dot += a[i] * b[i]
	}
	return float64(dot)
}
