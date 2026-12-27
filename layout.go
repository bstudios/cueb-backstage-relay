package main

import "regexp"

// Element is one movable box on the overlay. Coordinates are in pixels of
// the layout's own canvas (Width x Height).
type Element struct {
	X         int     `json:"x"`
	Y         int     `json:"y"`
	W         int     `json:"w"`
	H         int     `json:"h"`
	Visible   bool    `json:"visible"`
	Size      int     `json:"size"` // font size in canvas pixels
	Align     string  `json:"align"`
	Color     string  `json:"color"`
	Bg        string  `json:"bg"`
	BgOpacity float64 `json:"bgOpacity"`
	Label     bool    `json:"label"` // small caption above the value
}

// Cover is the full-frame card shown in "covered" mode.
type Cover struct {
	Bg    string `json:"bg"`
	Color string `json:"color"`
	Size  int    `json:"size"`
}

// Layout describes the overlay canvas and where each element sits on it.
type Layout struct {
	Width    int                `json:"width"`
	Height   int                `json:"height"`
	Radius   int                `json:"radius"`
	Cover    Cover              `json:"cover"`
	Elements map[string]Element `json:"elements"`
}

// elementKeys lists every element the overlay knows, in drawing order.
var elementKeys = []string{"title", "page", "line", "scene", "next", "showClock", "actClock", "timeOfDay", "pause", "message", "qr"}

// DefaultLayout is a 1920x1080 strip along the bottom with a message banner on top.
func DefaultLayout() Layout {
	const white, black, grey = "#ffffff", "#000000", "#c8d0da"
	el := func(x, y, w, h, size int, visible bool, align, color, bg string, op float64, label bool) Element {
		return Element{X: x, Y: y, W: w, H: h, Visible: visible, Size: size, Align: align, Color: color, Bg: bg, BgOpacity: op, Label: label}
	}
	return Layout{
		Width: 1920, Height: 1080, Radius: 14,
		Cover: Cover{Bg: "#101418", Color: white, Size: 96},
		Elements: map[string]Element{
			"title":     el(40, 40, 700, 70, 40, false, "left", white, black, 0.65, false),
			"page":      el(40, 890, 250, 150, 96, true, "center", white, black, 0.7, true),
			"line":      el(310, 890, 1170, 80, 46, true, "left", white, black, 0.7, false),
			"scene":     el(310, 980, 1170, 60, 32, true, "left", grey, black, 0.7, false),
			"next":      el(310, 810, 600, 60, 32, false, "left", white, black, 0.7, false),
			"showClock": el(1500, 890, 190, 150, 50, true, "center", white, black, 0.7, true),
			"actClock":  el(1700, 890, 180, 150, 50, true, "center", white, black, 0.7, true),
			"timeOfDay": el(1640, 40, 240, 80, 46, false, "center", white, black, 0.7, false),
			"pause":     el(560, 920, 800, 110, 60, true, "center", white, "#7a1f1f", 0.9, false),
			"message":   el(260, 60, 1400, 150, 60, true, "center", black, "#ffc400", 0.95, false),
			"qr":        el(1560, 150, 320, 320, 24, true, "center", black, white, 1, false),
		},
	}
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// Normalize repairs a layout so that it is always safe to render: unknown
// elements are dropped, missing ones filled from the default, numbers clamped.
func (l *Layout) Normalize() {
	def := DefaultLayout()
	l.Width = clamp(l.Width, 320, 7680, def.Width)
	l.Height = clamp(l.Height, 180, 4320, def.Height)
	l.Radius = clamp(l.Radius, 0, 200, 0)
	if !hexColor.MatchString(l.Cover.Bg) {
		l.Cover.Bg = def.Cover.Bg
	}
	if !hexColor.MatchString(l.Cover.Color) {
		l.Cover.Color = def.Cover.Color
	}
	l.Cover.Size = clamp(l.Cover.Size, 8, 1000, def.Cover.Size)
	out := make(map[string]Element, len(elementKeys))
	for _, k := range elementKeys {
		e, ok := l.Elements[k]
		d := def.Elements[k]
		if !ok {
			// Scale the default to this canvas so it lands somewhere sensible.
			e = d
			e.X, e.W = d.X*l.Width/def.Width, d.W*l.Width/def.Width
			e.Y, e.H = d.Y*l.Height/def.Height, d.H*l.Height/def.Height
			e.Size = d.Size * l.Height / def.Height
		}
		e.W = clamp(e.W, 20, l.Width, d.W)
		e.H = clamp(e.H, 20, l.Height, d.H)
		e.X = clamp(e.X, 0, l.Width-e.W, 0)
		e.Y = clamp(e.Y, 0, l.Height-e.H, 0)
		e.Size = clamp(e.Size, 6, 1000, d.Size)
		if e.Align != "left" && e.Align != "center" && e.Align != "right" {
			e.Align = d.Align
		}
		if !hexColor.MatchString(e.Color) {
			e.Color = d.Color
		}
		if !hexColor.MatchString(e.Bg) {
			e.Bg = d.Bg
		}
		if !(e.BgOpacity >= 0 && e.BgOpacity <= 1) { // also catches NaN
			e.BgOpacity = d.BgOpacity
		}
		out[k] = e
	}
	l.Elements = out
}

// clamp limits v to [lo, hi]; values below lo that look unset (<= 0 when lo > 0) take def.
func clamp(v, lo, hi, def int) int {
	if hi < lo {
		hi = lo
	}
	if v < lo {
		if v <= 0 && def >= lo && def <= hi {
			return def
		}
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
