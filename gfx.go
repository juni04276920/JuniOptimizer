//go:build windows

package main

import "math"

type rect struct{ x, y, w, h int }

type buf struct {
	w, h               int
	pix                []uint32
	cx0, cy0, cx1, cy1 int
}

func (b *buf) clip(r rect) {
	b.cx0, b.cy0, b.cx1, b.cy1 = max(r.x, 0), max(r.y, 0), min(r.x+r.w, b.w), min(r.y+r.h, b.h)
}
func (b *buf) noclip() { b.cx0, b.cy0, b.cx1, b.cy1 = 0, 0, b.w, b.h }

func (b *buf) blend(x, y int, c uint32, a float64) {
	if a <= 0 || x < b.cx0 || y < b.cy0 || x >= b.cx1 || y >= b.cy1 {
		return
	}
	if a > 1 {
		a = 1
	}
	i := y*b.w + x
	d := b.pix[i]
	dr, dg, db := float64(d>>16&255), float64(d>>8&255), float64(d&255)
	sr, sg, sb := float64(c>>16&255), float64(c>>8&255), float64(c&255)
	r := uint32(dr + (sr-dr)*a + 0.5)
	g := uint32(dg + (sg-dg)*a + 0.5)
	bl := uint32(db + (sb-db)*a + 0.5)
	b.pix[i] = r<<16 | g<<8 | bl
}

func lerpC(c1, c2 uint32, t float64) uint32 {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	f := func(s uint) uint32 {
		a, b := float64(c1>>s&255), float64(c2>>s&255)
		return uint32(a + (b-a)*t + 0.5)
	}
	return f(16)<<16 | f(8)<<8 | f(0)
}

func sdfRR(px, py, cx, cy, hw, hh, rad float64) float64 {
	qx := math.Abs(px-cx) - (hw - rad)
	qy := math.Abs(py-cy) - (hh - rad)
	ox, oy := math.Max(qx, 0), math.Max(qy, 0)
	return math.Sqrt(ox*ox+oy*oy) + math.Min(math.Max(qx, qy), 0) - rad
}

func (b *buf) rr(x, y, w, h int, rad float64, c1, c2 uint32, a float64, vert bool) {
	if w <= 0 || h <= 0 {
		return
	}
	hw, hh := float64(w)/2, float64(h)/2
	cx, cy := float64(x)+hw, float64(y)+hh
	rad = math.Min(rad, math.Min(hw, hh))
	for py := max(y-1, b.cy0); py < min(y+h+1, b.cy1); py++ {
		for px := max(x-1, b.cx0); px < min(x+w+1, b.cx1); px++ {
			cov := 0.5 - sdfRR(float64(px)+.5, float64(py)+.5, cx, cy, hw, hh, rad)
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			t := float64(px-x) / float64(w)
			if vert {
				t = float64(py-y) / float64(h)
			}
			b.blend(px, py, lerpC(c1, c2, t), a*cov)
		}
	}
}

func (b *buf) stroke(x, y, w, h int, rad float64, c uint32, a float64) {
	if w <= 0 || h <= 0 {
		return
	}
	hw, hh := float64(w)/2, float64(h)/2
	cx, cy := float64(x)+hw, float64(y)+hh
	rad = math.Min(rad, math.Min(hw, hh))
	for py := max(y-1, b.cy0); py < min(y+h+1, b.cy1); py++ {
		for px := max(x-1, b.cx0); px < min(x+w+1, b.cx1); px++ {
			d := sdfRR(float64(px)+.5, float64(py)+.5, cx, cy, hw, hh, rad)
			cov := 1 - math.Abs(d+0.5)
			if cov > 0 {
				b.blend(px, py, c, a*cov)
			}
		}
	}
}

func (b *buf) disc(cx, cy, r float64, c uint32, a float64) {
	for py := int(cy - r - 1); py <= int(cy+r+1); py++ {
		for px := int(cx - r - 1); px <= int(cx+r+1); px++ {
			d := math.Hypot(float64(px)+.5-cx, float64(py)+.5-cy)
			if cov := r + 0.5 - d; cov > 0 {
				b.blend(px, py, c, a*math.Min(cov, 1))
			}
		}
	}
}

func (b *buf) line(x1, y1, x2, y2, th float64, c uint32, a float64) {
	minx, maxx := math.Min(x1, x2)-th-1, math.Max(x1, x2)+th+1
	miny, maxy := math.Min(y1, y2)-th-1, math.Max(y1, y2)+th+1
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	for py := int(miny); py <= int(maxy); py++ {
		for px := int(minx); px <= int(maxx); px++ {
			fx, fy := float64(px)+.5, float64(py)+.5
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, ((fx-x1)*dx+(fy-y1)*dy)/l2))
			}
			d := math.Hypot(fx-(x1+t*dx), fy-(y1+t*dy))
			if cov := th/2 + 0.5 - d; cov > 0 {
				b.blend(px, py, c, a*math.Min(cov, 1))
			}
		}
	}
}

func glass(b *buf, r rect, rad float64, a float64) {
	b.rr(r.x, r.y, r.w, r.h, rad, 0xFFFFFF, 0xC4B5FD, 0.075*a, true)
	b.stroke(r.x, r.y, r.w, r.h, rad, 0xFFFFFF, 0.17*a)
	b.rr(r.x+int(rad), r.y+1, r.w-2*int(rad), 1, 0, 0xFFFFFF, 0xFFFFFF, 0.20*a, false)
}

func genBG(w, h int) []uint32 {
	pix := make([]uint32, w*h)
	type blob struct{ cx, cy, r, R, G, B, I float64 }
	bl := []blob{{0.10, 0.02, 0.62, 124, 77, 255, 0.60}, {0.95, 0.18, 0.46, 236, 72, 153, 0.38}, {0.55, 1.05, 0.70, 34, 211, 238, 0.34}, {0.00, 0.90, 0.48, 99, 102, 241, 0.34}, {0.78, 0.62, 0.34, 168, 85, 247, 0.20}}
	fw, fh := float64(w), float64(h)
	m := math.Max(fw, fh)
	for y := 0; y < h; y++ {
		fy := float64(y) / fh
		for x := 0; x < w; x++ {
			fx := float64(x) / fw
			t := fx*0.35 + fy*0.65
			r, g, bb := 9+t*8, 7+t*6, 28+t*30
			for _, k := range bl {
				dx, dy := float64(x)-k.cx*fw, float64(y)-k.cy*fh
				d := math.Sqrt(dx*dx+dy*dy) / (k.r * m)
				if d < 1 {
					f := 1 - d
					f = f * f * (3 - 2*f) * k.I
					r += (k.R - r) * f * 0.55
					g += (k.G - g) * f * 0.55
					bb += (k.B - bb) * f * 0.55
				}
			}
			v := 1 - 0.55*((fx-.5)*(fx-.5)+(fy-.5)*(fy-.5))
			pix[y*w+x] = uint32(math.Min(255, r*v))<<16 | uint32(math.Min(255, g*v))<<8 | uint32(math.Min(255, bb*v))
		}
	}
	return pix
}

// ring draws a circular progress gauge (starts at 12 o'clock, clockwise).
func (b *buf) ring(cx, cy, r, th, frac float64, c1, c2 uint32) {
	for py := int(cy - r - th); py <= int(cy+r+th); py++ {
		for px := int(cx - r - th); px <= int(cx+r+th); px++ {
			dx, dy := float64(px)+.5-cx, float64(py)+.5-cy
			cov := th/2 + 0.5 - math.Abs(math.Hypot(dx, dy)-r)
			if cov <= 0 {
				continue
			}
			cov = math.Min(cov, 1)
			b.blend(px, py, 0xFFFFFF, 0.09*cov)
			ang := math.Atan2(dx, -dy)
			if ang < 0 {
				ang += 2 * math.Pi
			}
			if f := ang / (2 * math.Pi); f <= frac {
				b.blend(px, py, lerpC(c1, c2, f), cov)
			}
		}
	}
}
