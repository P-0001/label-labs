// Package label converts between YOLO .txt lines and pixel-space labels and
// owns the .ll_meta transforms. No IO. Output is byte-for-byte what the
// original JavaScript implementation wrote, checked by the golden tests in
// golden_test.go against backend/testdata.
package label

import (
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

const (
	bboxFieldCount            = 5 // class_id, cx, cy, w, h
	keypointGroupSize         = 3 // kx, ky, kv per keypoint
	coordPrecision            = 6 // labelToYoloLine
	fingerprintPrecision      = 3 // LabelFingerprint bbox
	keypointFingerprintPrec   = 2 // LabelFingerprint keypoints
	defaultKeypointVisibility = 2
)

// Keypoint is one pose keypoint in pixel coordinates; V is its visibility.
type Keypoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	V int     `json:"v"`
}

// UnmarshalJSON defaults a missing/null "v" to visible, matching the JS
// `kp.v ?? DEFAULT_KEYPOINT_VISIBILITY` at every keypoint consumer. Without
// this a renderer payload that omits v would serialise as visibility 0.
func (k *Keypoint) UnmarshalJSON(b []byte) error {
	var raw struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
		V *int    `json:"v"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	k.X, k.Y, k.V = raw.X, raw.Y, defaultKeypointVisibility
	if raw.V != nil {
		k.V = *raw.V
	}
	return nil
}

// Label mirrors the renderer's "pixel coords" label shape:
// { type, class_id, x1, y1, x2, y2, keypoints?, confidence?, ai_generated? }
type Label struct {
	Type        string     `json:"type"` // "bbox" | "pose"
	ClassID     int        `json:"class_id"`
	X1          float64    `json:"x1"`
	Y1          float64    `json:"y1"`
	X2          float64    `json:"x2"`
	Y2          float64    `json:"y2"`
	Keypoints   []Keypoint `json:"keypoints,omitempty"`
	Confidence  *float64   `json:"confidence,omitempty"`
	AIGenerated *bool      `json:"ai_generated,omitempty"`
}

// FixedJS reproduces JS's Number.prototype.toFixed(digits) exactly. Every
// formatting site in this package routes through it, which is what keeps the
// .txt output byte-identical to files written by earlier versions.
//
// ECMA-262 Number.prototype.toFixed: with x the exact float64 value, "let n
// be an integer for which n / 10^f - x is as close to zero as possible; if
// there are two such n, pick the larger n". That is round-half-up on the
// exact binary value, which differs from strconv.FormatFloat's
// round-half-even at genuine ties such as 0.0625.toFixed(3) ("0.063" in JS,
// "0.062" from strconv). Ties are common here: pixel coords divided by
// power-of-two image sizes land on them constantly. big.Rat keeps the
// arithmetic exact so no double rounding sneaks back in.
func FixedJS(v float64, digits int) string {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 0) {
		if v < 0 {
			return "-Infinity"
		}
		return "Infinity"
	}
	// Per spec, toFixed falls back to ToString (exponential form) at or
	// above 1e21. Unreachable for normalised coords but kept for fidelity.
	if math.Abs(v) >= 1e21 {
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	// JS emits "-" for any x < 0, including values that round to zero
	// ((-1e-9).toFixed(6) === "-0.000000"), but not for -0 itself.
	neg := v < 0
	av := math.Abs(v)

	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	r := new(big.Rat).SetFloat64(av)
	r.Mul(r, new(big.Rat).SetInt(scale))
	r.Add(r, big.NewRat(1, 2))
	n := new(big.Int).Quo(r.Num(), r.Denom()) // floor for non-negative r

	s := n.String()
	if digits > 0 {
		if len(s) <= digits {
			s = strings.Repeat("0", digits-len(s)+1) + s
		}
		s = s[:len(s)-digits] + "." + s[len(s)-digits:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

var wsRe = regexp.MustCompile(`\s+`)

// ParseYoloLine parses one .txt line into pixel coordinates, or nil if the
// line is not a valid label.
func ParseYoloLine(line string, imgW, imgH float64) *Label {
	parts := wsRe.Split(strings.TrimSpace(line), -1)
	if len(parts) < bboxFieldCount {
		return nil
	}
	classID, err := strconv.Atoi(parts[0])
	if err != nil {
		return nil
	}
	cx, e1 := strconv.ParseFloat(parts[1], 64)
	cy, e2 := strconv.ParseFloat(parts[2], 64)
	w, e3 := strconv.ParseFloat(parts[3], 64)
	h, e4 := strconv.ParseFloat(parts[4], 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return nil
	}

	parsed := &Label{
		Type:    "bbox",
		ClassID: classID,
		X1:      (cx - w/2) * imgW,
		Y1:      (cy - h/2) * imgH,
		X2:      (cx + w/2) * imgW,
		Y2:      (cy + h/2) * imgH,
	}

	if len(parts) > bboxFieldCount {
		var kpts []Keypoint
		for i := bboxFieldCount; i+1 < len(parts); i += keypointGroupSize {
			kx, ekx := strconv.ParseFloat(parts[i], 64)
			ky, eky := strconv.ParseFloat(parts[i+1], 64)
			if ekx != nil || eky != nil {
				break
			}
			kv := defaultKeypointVisibility
			if i+2 < len(parts) {
				if f, e := strconv.ParseFloat(parts[i+2], 64); e == nil {
					kv = int(math.Round(f))
				}
			}
			kpts = append(kpts, Keypoint{X: kx * imgW, Y: ky * imgH, V: kv})
		}
		if len(kpts) > 0 {
			parsed.Type = "pose"
			parsed.Keypoints = kpts
		}
	}
	return parsed
}

// clampedBox is the clamp-then-normalize step shared by LabelToYoloLine and
// LabelFingerprint; they must agree or meta entries stop matching their lines.
func clampedBox(a *Label, imgW, imgH float64) (cx, cy, w, h float64) {
	lx := clamp(math.Min(a.X1, a.X2), 0, imgW)
	rx := clamp(math.Max(a.X1, a.X2), 0, imgW)
	ty := clamp(math.Min(a.Y1, a.Y2), 0, imgH)
	by := clamp(math.Max(a.Y1, a.Y2), 0, imgH)
	cx = ((lx + rx) / 2) / imgW
	cy = ((ty + by) / 2) / imgH
	w = (rx - lx) / imgW
	h = (by - ty) / imgH
	return
}

// LabelToYoloLine formats a label as a normalized YOLO line.
func LabelToYoloLine(a *Label, imgW, imgH float64) string {
	cx, cy, w, h := clampedBox(a, imgW, imgH)
	line := strconv.Itoa(a.ClassID) + " " +
		FixedJS(cx, coordPrecision) + " " + FixedJS(cy, coordPrecision) + " " +
		FixedJS(w, coordPrecision) + " " + FixedJS(h, coordPrecision)

	if a.Type == "pose" {
		for _, kp := range a.Keypoints {
			kx := FixedJS(clamp(kp.X, 0, imgW)/imgW, coordPrecision)
			ky := FixedJS(clamp(kp.Y, 0, imgH)/imgH, coordPrecision)
			line += " " + kx + " " + ky + " " + strconv.Itoa(kp.V)
		}
	}
	return line
}

// LabelFingerprint identifies a .txt line so meta entries can be matched back
// to it.
func LabelFingerprint(a *Label, imgW, imgH float64) string {
	cx, cy, w, h := clampedBox(a, imgW, imgH)
	base := strconv.Itoa(a.ClassID) + " " +
		FixedJS(cx, fingerprintPrecision) + " " + FixedJS(cy, fingerprintPrecision) + " " +
		FixedJS(w, fingerprintPrecision) + " " + FixedJS(h, fingerprintPrecision)
	if a.Type == "pose" && len(a.Keypoints) > 0 {
		parts := make([]string, len(a.Keypoints))
		for i, k := range a.Keypoints {
			kx := FixedJS(clamp(k.X, 0, imgW)/imgW, keypointFingerprintPrec)
			ky := FixedJS(clamp(k.Y, 0, imgH)/imgH, keypointFingerprintPrec)
			parts[i] = kx + "," + ky
		}
		return base + " k:" + strings.Join(parts, ";")
	}
	return base
}
