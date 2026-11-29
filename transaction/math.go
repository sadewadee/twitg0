package transaction

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"
)

// cubic evaluates a CSS cubic-bezier easing curve, the way the x.com loading
// animation does.
type cubic []float64

func (c cubic) value(t float64) float64 {
	var startGradient, endGradient, start, mid float64
	end := 1.0

	if t <= 0 {
		if c[0] > 0 {
			startGradient = c[1] / c[0]
		} else if c[1] == 0 && c[2] > 0 {
			startGradient = c[3] / c[2]
		}
		return startGradient * t
	}
	if t >= 1 {
		if c[2] < 1 {
			endGradient = (c[3] - 1) / (c[2] - 1)
		} else if c[2] == 1 && c[0] < 1 {
			endGradient = (c[1] - 1) / (c[0] - 1)
		}
		return 1 + endGradient*(t-1)
	}
	for start < end {
		mid = (start + end) / 2
		xEst := bezier(c[0], c[2], mid)
		if math.Abs(t-xEst) < 0.00001 {
			return bezier(c[1], c[3], mid)
		}
		if xEst < t {
			start = mid
		} else {
			end = mid
		}
	}
	return bezier(c[1], c[3], mid)
}

func bezier(a, b, m float64) float64 {
	return 3*a*(1-m)*(1-m)*m + 3*b*(1-m)*m*m + m*m*m
}

func interpolate(from, to []float64, f float64) []float64 {
	out := make([]float64, len(from))
	for i := range from {
		out[i] = from[i]*(1-f) + to[i]*f
	}
	return out
}

func rotationMatrix(deg float64) []float64 {
	rad := deg * math.Pi / 180
	return []float64{math.Cos(rad), -math.Sin(rad), math.Sin(rad), math.Cos(rad)}
}

// rotationMatrix6 is the rotation as a 2D affine matrix in CSS order,
// [cos, sin, -sin, cos, 0, 0]. The id is built with rotationMatrix; this
// is the other form the web app's helper module offers.
func rotationMatrix6(deg float64) []float64 {
	rad := deg * math.Pi / 180
	cos, sin := math.Cos(rad), math.Sin(rad)
	return []float64{cos, sin, -sin, cos, 0, 0}
}

// base64Encode is standard base64 with padding; the id strips the padding.
func base64Encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// base64Decode decodes standard base64, or returns s's own bytes when it
// is not base64.
func base64Decode(s string) []byte {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b
	}
	return []byte(s)
}

// round2 matches Python's round(x, 2): correctly rounded from the exact
// binary value, which is what strconv does too.
func round2(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return v
}

// floatToHex mirrors the web app's helper: integer part in
// upper-case hex, then '.', then the fractional hex digits.
func floatToHex(x float64) string {
	var sb []string
	quotient := math.Trunc(x)
	fraction := x - quotient
	for quotient > 0 {
		quotient = math.Trunc(x / 16)
		remainder := int(x - quotient*16)
		sb = append([]string{hexDigit(remainder)}, sb...)
		x = quotient
	}
	if fraction == 0 {
		return strings.Join(sb, "")
	}
	sb = append(sb, ".")
	for fraction > 0 {
		fraction *= 16
		integer := math.Trunc(fraction)
		fraction -= integer
		sb = append(sb, hexDigit(int(integer)))
	}
	return strings.Join(sb, "")
}

func hexDigit(n int) string {
	if n > 9 {
		return string(rune(n + 55))
	}
	return strconv.Itoa(n)
}

func isOdd(n int) float64 {
	if n%2 != 0 {
		return -1
	}
	return 0
}
