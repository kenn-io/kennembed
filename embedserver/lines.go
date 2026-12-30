package embedserver

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"image"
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
	x, y        float64 // center in the source image
	w, h, angle float64
	text        string
}

func (r *lineReader) read(ctx context.Context, data []byte) (completion, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return completion{}, errReaderInput
	}
	if err := ctx.Err(); err != nil {
		return completion{}, err
	}
	width, height := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	// Include padding in the area limit. The detector needs at least one
	// row per eight columns, but crops use the unpadded image scale.
	scale := min(2000/math.Sqrt(width*max(height, width/8)), max(1, min(736/min(width, height), 2000/max(width, height))))
	side := func(n float64) int { return 32 * max(1, int(math.Round(n*scale/32))) }
	w, h := side(width), side(height)
	paddedHeight := max(h, 32*((w+255)/256))
	page := image.NewRGBA(image.Rect(0, 0, w, paddedHeight))
	draw.Draw(page, image.Rect(0, h, w, paddedHeight), image.NewUniform(src.At(0, 0)), image.Point{}, draw.Src)
	draw.BiLinear.Scale(page, image.Rect(0, 0, w, h), src, src.Bounds(), draw.Src, nil)
	scores, err := r.detector.runFloat(ctx, "x", []int64{1, 3, int64(paddedHeight), int64(w)}, bgrPlanes(page, true), []string{"fetch_name_0"}, []int{paddedHeight * w}, []int64{1, 1, int64(paddedHeight), int64(w)})
	if err != nil {
		return completion{}, err
	}
	boxes, rowAngle := detectLines(scores[0], w, width/float64(w), height/float64(h))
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
		sin, cos := math.Sincos(box.angle)
		transform := f64.Aff3{cos * sx, sin * sx, (box.w/2 - cos*box.x - sin*box.y) * sx, -sin * sy, cos * sy, (box.h/2 + sin*box.x - cos*box.y) * sy}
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
	return completion{text: readingOrder(lines, rowAngle), reason: "stop"}, ctx.Err()
}

// Consume the score map. Join pixels across a one-pixel gap, as RapidOCR's 2×2 dilation does.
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
			for v := max(0, y-2); v <= min(h-1, y+2); v++ {
				for u := max(0, x-2); u <= min(w-1, x+2); u++ {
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

// Short words don't have a reliable baseline. Only rotate groups whose
// spread along the major axis is more than three times that across it.
func lineAngle(g []point) (float64, bool) {
	var x, y float64
	for _, p := range g {
		x += p.x
		y += p.y
	}
	x /= float64(len(g))
	y /= float64(len(g))
	var xx, xy, yy float64
	for _, p := range g {
		dx, dy := p.x-x, p.y-y
		xx += dx * dx
		xy += dx * dy
		yy += dy * dy
	}
	d := math.Hypot(xx-yy, 2*xy)
	if xx+yy+d <= 9*(xx+yy-d) {
		return 0, false
	}
	angle := math.Atan2(2*xy, xx-yy) / 2
	// Read vertical labels bottom to top.
	if angle > math.Pi/4 {
		angle -= math.Pi
	}
	return angle, true
}

func detectLines(scores []float32, w int, sx, sy float64) ([]textLine, float64) {
	var boxes []textLine
	var angles []float64
	for _, g := range textGroups(scores, w, sx, sy) {
		angle, long := lineAngle(g)
		sin, cos := math.Sincos(angle)
		left, right, top, bottom := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		for _, p := range g {
			x, y := cos*p.x+sin*p.y, cos*p.y-sin*p.x
			left, right = min(left, x), max(right, x)
			top, bottom = min(top, y), max(bottom, y)
		}
		// The dilation also adds a detector pixel to each box's right and bottom.
		width, height := right-left+sx, bottom-top+sy
		if width < 3*sx || height < 3*sy {
			continue
		}
		// Expand both ends by 1.6 times the area divided by the perimeter.
		extra := 1.6 * width * height / (width + height)
		x, y := (left+right+sx)/2, (top+bottom+sy)/2
		boxes = append(boxes, textLine{x: cos*x - sin*y, y: sin*x + cos*y, w: width + extra, h: height + extra, angle: angle})
		if long && angle > -math.Pi/4 {
			angles = append(angles, angle)
		}
	}
	if len(angles) == 0 {
		return boxes, 0
	}
	slices.Sort(angles)
	n := len(angles)
	return boxes, (angles[(n-1)/2] + angles[n/2]) / 2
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

func readingOrder(lines []textLine, rowAngle float64) string {
	sin, cos := math.Sincos(rowAngle)
	for i, line := range lines {
		lines[i].x, lines[i].y = cos*line.x+sin*line.y, cos*line.y-sin*line.x
	}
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
