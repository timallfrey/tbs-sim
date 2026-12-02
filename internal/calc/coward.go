package calc

import "math"

// CowardZone classifies a methane/oxygen mixture on the Coward diagram.
type CowardZone string

const (
	// ZoneExplosive: inside the explosive triangle.
	ZoneExplosive CowardZone = "explosive"
	// ZoneFuelRich: not explosive, but becomes explosive if air is added
	// (mixing toward fresh air passes through the triangle).
	ZoneFuelRich CowardZone = "fuel-rich"
	// ZoneFuelLean: not explosive, but becomes explosive if methane is added
	// (mixing toward pure methane passes through the triangle).
	ZoneFuelLean CowardZone = "fuel-lean"
	// ZoneInert: not explosive, and adding air or methane can't make it so.
	ZoneInert CowardZone = "not-explosive"
	// ZoneUnknown: CH4 or O2 not available.
	ZoneUnknown CowardZone = "unknown"
)

// airLineEps keeps clamped points strictly inside the physical domain:
// physically nothing (10⁻⁶ % O2), numerically well clear of rounding.
const airLineEps = 1e-6

// Pt is a point on the Coward diagram: CH4 % (x), O2 % (y).
type Pt struct {
	CH4 float64 `json:"ch4_pct"`
	O2  float64 `json:"o2_pct"`
}

// CowardTriangle returns the explosive triangle's vertices: LEL, UEL, nose.
func CowardTriangle() [3]Pt {
	return [3]Pt{
		{CowardLELCH4Pct, AirLineO2(CowardLELCH4Pct)},
		{CowardUELCH4Pct, AirLineO2(CowardUELCH4Pct)},
		{CowardNoseCH4Pct, CowardNoseO2Pct},
	}
}

// AirLineO2 is the O2 % of fresh air diluted with methane to ch4 %.
func AirLineO2(ch4 float64) float64 { return AirO2Pct * (1 - ch4/100) }

// FreshAir and PureMethane are the mixing end points.
var (
	FreshAir    = Pt{0, AirO2Pct}
	PureMethane = Pt{100, 0}
)

// Coward classifies a mixture (inputs clamped to the physical domain; see
// constants.go). Adding air moves a mixture in a straight line
// toward FreshAir; adding methane, toward PureMethane. A mixture that is not
// explosive is fuel-rich or fuel-lean if that line crosses the triangle.
func Coward(ch4, o2 float64) CowardZone { return zoneIn(ch4, o2, CowardTriangle()) }

// zoneIn classifies a mixture against an explosive triangle whose LEL and
// UEL lie on the air line, with fuel % on x and O2 % on y: methane alone
// (Coward), or a combustible mixture (Explosibility). Adding air moves
// toward FreshAir, adding the same fuel toward PureMethane (100 % fuel).
func zoneIn(ch4, o2 float64, tri [3]Pt) CowardZone {
	if math.IsNaN(ch4) || math.IsNaN(o2) {
		return ZoneUnknown
	}
	// Physical domain: see constants.go. Clamp to just below the air line,
	// not onto it: LEL and UEL lie on the line, and exact collinearity
	// would leave the result to floating-point rounding.
	ch4 = max(ch4, 0)
	raw := Pt{ch4, o2}
	p := Pt{ch4, min(o2, AirLineO2(ch4)-airLineEps)}
	switch {
	case inTriangle(raw, tri) || inTriangle(p, tri): // boundary counts as explosive
		return ZoneExplosive
	case segmentHitsTriangle(p, FreshAir, tri):
		return ZoneFuelRich
	case segmentHitsTriangle(p, PureMethane, tri):
		return ZoneFuelLean
	}
	return ZoneInert
}

func cross(o, a, b Pt) float64 {
	return (a.CH4-o.CH4)*(b.O2-o.O2) - (a.O2-o.O2)*(b.CH4-o.CH4)
}

// inTriangle includes the boundary.
func inTriangle(p Pt, t [3]Pt) bool {
	d1, d2, d3 := cross(t[0], t[1], p), cross(t[1], t[2], p), cross(t[2], t[0], p)
	neg := d1 < 0 || d2 < 0 || d3 < 0
	pos := d1 > 0 || d2 > 0 || d3 > 0
	return !(neg && pos)
}

func segmentsIntersect(a, b, c, d Pt) bool {
	d1, d2 := cross(c, d, a), cross(c, d, b)
	d3, d4 := cross(a, b, c), cross(a, b, d)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	on := func(p, q, r Pt) bool { // r on segment pq, given collinear
		return math.Min(p.CH4, q.CH4) <= r.CH4 && r.CH4 <= math.Max(p.CH4, q.CH4) &&
			math.Min(p.O2, q.O2) <= r.O2 && r.O2 <= math.Max(p.O2, q.O2)
	}
	return (d1 == 0 && on(c, d, a)) || (d2 == 0 && on(c, d, b)) ||
		(d3 == 0 && on(a, b, c)) || (d4 == 0 && on(a, b, d))
}

func segmentHitsTriangle(a, b Pt, t [3]Pt) bool {
	if inTriangle(b, t) {
		return true
	}
	for i := range 3 {
		if segmentsIntersect(a, b, t[i], t[(i+1)%3]) {
			return true
		}
	}
	return false
}

// CowardRegions returns display polygons for the explosive, fuel-rich and
// fuel-lean zones, derived from the same triangle Coward classifies with.
// Because LEL and UEL lie on the air line (which runs from FreshAir to
// PureMethane), the triangle's "shadow" from fresh air is bounded by the air
// line and the ray from FreshAir through the nose; its shadow from pure
// methane by the air line and the ray from PureMethane through the nose.
// Everything else on the diagram is not explosive.
func CowardRegions() map[CowardZone][]Pt { return regionsOf(CowardTriangle()) }

func regionsOf(tri [3]Pt) map[CowardZone][]Pt {
	lel, uel, nose := tri[0], tri[1], tri[2]
	return map[CowardZone][]Pt{
		ZoneExplosive: {lel, uel, nose},
		ZoneFuelRich:  {uel, PureMethane, rayToAxis(FreshAir, nose, false), nose},
		ZoneFuelLean:  {lel, FreshAir, rayToAxis(PureMethane, nose, true), nose},
	}
}

// rayToAxis extends the ray from a through b to the CH4 = 0 axis (toCH4Axis)
// or the O2 = 0 axis.
func rayToAxis(a, b Pt, toCH4Axis bool) Pt {
	dx, dy := b.CH4-a.CH4, b.O2-a.O2
	if toCH4Axis {
		t := -a.CH4 / dx
		return Pt{0, a.O2 + t*dy}
	}
	t := -a.O2 / dy
	return Pt{a.CH4 + t*dx, 0}
}
