package embedserver

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
)

// character_dict from the pinned PP-OCRv6_tiny_rec_onnx inference.yml,
// concatenated in class order. The first class is blank and the last is space.
//
//go:embed ppocrv6.txt
var tinyDictionary string

var tinyClasses = []rune("\x00" + tinyDictionary + " ")

type lineReader struct {
	detector, recognizer *ort
}

type textLine struct {
	x, y, w, h float64 // center and size in deskewed image coordinates
	text       string
}

func (r *lineReader) read(ctx context.Context, data []byte) (completion, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return completion{}, errReaderInput
	}
	// Both models discard alpha. Keep light and dark ink visible on clear PNGs.
	if opaque, ok := src.(interface{ Opaque() bool }); !ok || !opaque.Opaque() {
		flat := image.NewRGBA(src.Bounds())
		draw.Draw(flat, flat.Bounds(), image.NewUniform(color.Gray{Y: 128}), image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), src, src.Bounds().Min, draw.Over)
		src = flat
	}
	width, height := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	// Limit detector area so long scroll captures retain legible text.
	scale := min(2000/math.Sqrt(width*height), max(1, 736/min(width, height)))
	side := func(n float64) int { return 32 * max(1, int(math.Round(n*scale/32))) }
	w, h := side(width), side(height)
	page := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(page, page.Bounds(), src, src.Bounds(), draw.Src, nil)
	scores, err := r.detector.runFloat(ctx, "x", []int64{1, 3, int64(h), int64(w)}, bgrPlanes(page, true), []string{"fetch_name_0"}, []int{h * w}, []int64{1, 1, int64(h), int64(w)})
	if err != nil {
		return completion{}, err
	}
	boxes, angle := detectLines(scores[0], w, width/float64(w), height/float64(h))
	sin, cos := math.Sincos(angle)
	var lines []textLine
	for _, box := range boxes {
		if err := ctx.Err(); err != nil {
			return completion{}, err
		}
		// Rotate the page back and stretch just this box to the recognizer's stride.
		const height = 48
		steps := int(math.Ceil(height * box.w / box.h / 8))
		width := steps * 8
		sx, sy := float64(width)/box.w, height/box.h
		transform := f64.Aff3{cos * sx, sin * sx, (box.w/2 - box.x) * sx, -sin * sy, cos * sy, (box.h/2 - box.y) * sy}
		crop := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.BiLinear.Transform(crop, transform, src, src.Bounds(), draw.Src, nil)
		out, err := r.recognizer.runFloat(ctx, "x", []int64{1, 3, height, int64(width)}, bgrPlanes(crop, true), []string{"fetch_name_0"}, []int{steps * len(tinyClasses)}, []int64{1, int64(steps), int64(len(tinyClasses))})
		if err != nil {
			return completion{}, err
		}
		box.text = decodeLine(out[0])
		if box.text != "" {
			lines = append(lines, box)
		}
	}
	return completion{text: readingOrder(lines), reason: "stop"}, ctx.Err()
}

// Consume the score map, marking pixels as soon as they enter the flood fill.
func textGroups(scores []float32, w int, sx, sy float64) [][]point {
	h := len(scores) / w
	var groups [][]point
	var queue []int
	for i, score := range scores {
		if score <= 0.3 {
			continue
		}
		queue = append(queue[:0], i)
		scores[i] = 0
		sum := float64(score)
		for j := 0; j < len(queue); j++ {
			x, y := queue[j]%w, queue[j]/w
			for v := max(0, y-1); v <= min(h-1, y+1); v++ {
				for u := max(0, x-1); u <= min(w-1, x+1); u++ {
					k := v*w + u
					if scores[k] > 0.3 {
						sum += float64(scores[k])
						scores[k] = 0
						queue = append(queue, k)
					}
				}
			}
		}
		if sum < 0.5*float64(len(queue)) {
			continue
		}
		group := make([]point, len(queue))
		for j, k := range queue {
			group[j] = point{float64(k%w) * sx, float64(k/w) * sy}
		}
		groups = append(groups, group)
	}
	return groups
}

// Pool centered moments so the space between lines doesn't affect page tilt.
func pageTilt(groups [][]point) float64 {
	var xx, xy, yy float64
	for _, g := range groups {
		left, right, top, bottom := g[0].x, g[0].x, g[0].y, g[0].y
		var x, y float64
		for _, p := range g {
			left, right = min(left, p.x), max(right, p.x)
			top, bottom = min(top, p.y), max(bottom, p.y)
			x += p.x
			y += p.y
		}
		if right-left < 5*(bottom-top) {
			continue
		}
		x /= float64(len(g))
		y /= float64(len(g))
		for _, p := range g {
			dx, dy := p.x-x, p.y-y
			xx += dx * dx
			xy += dx * dy
			yy += dy * dy
		}
	}
	if xx < yy {
		return 0
	}
	return math.Atan2(2*xy, xx-yy) / 2
}

func detectLines(scores []float32, w int, sx, sy float64) ([]textLine, float64) {
	groups := textGroups(scores, w, sx, sy)
	angle := pageTilt(groups)
	sin, cos := math.Sincos(angle)
	var boxes []textLine
	for _, g := range groups {
		left, right, top, bottom := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		for _, p := range g {
			x, y := cos*p.x+sin*p.y, cos*p.y-sin*p.x
			left, right = min(left, x), max(right, x)
			top, bottom = min(top, y), max(bottom, y)
		}
		width, height := right-left, bottom-top
		if width < 3*sx || height < 3*sy {
			continue
		}
		// Expand both ends by 1.6 times the area divided by the perimeter.
		extra := 1.6 * width * height / (width + height)
		boxes = append(boxes, textLine{x: (left + right) / 2, y: (top + bottom) / 2, w: width + extra, h: height + extra})
	}
	return boxes, angle
}

func decodeLine(scores []float32) string {
	var text strings.Builder
	var prev, count int
	var sum float64
	for step := range slices.Chunk(scores, len(tinyClasses)) {
		best := 0
		for i, s := range step {
			if s > step[best] {
				best = i
			}
		}
		if best != 0 && best != prev {
			text.WriteRune(tinyClasses[best])
			sum += float64(step[best])
			count++
		}
		prev = best
	}
	if sum < 0.5*float64(count) {
		return ""
	}
	return strings.TrimSpace(text.String())
}

func readingOrder(lines []textLine) string {
	slices.SortFunc(lines, func(a, b textLine) int { return cmp.Compare(a.y, b.y) })
	var rows []string
	for len(lines) > 0 {
		n := 1
		for n < len(lines) && lines[n].y-lines[0].y < lines[n].h/2 {
			n++
		}
		row := lines[:n]
		slices.SortFunc(row, func(a, b textLine) int { return cmp.Compare(a.x, b.x) })
		words := make([]string, n)
		for i, line := range row {
			words[i] = line.text
		}
		rows = append(rows, strings.Join(words, " "))
		lines = lines[n:]
	}
	return strings.Join(rows, "\n")
}
