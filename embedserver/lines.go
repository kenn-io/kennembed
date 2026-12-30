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
	x, y float64 // center in the source image
	w, h float64
	text string
}

func (r *lineReader) read(ctx context.Context, data []byte) (completion, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return completion{}, errReaderInput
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
	var lines []textLine
	for _, box := range detectLines(scores[0], w, width/float64(w), height/float64(h)) {
		rect := image.Rect(int(box.x-box.w/2), int(box.y-box.h/2), int(math.Ceil(box.x+box.w/2)), int(math.Ceil(box.y+box.h/2))).Intersect(src.Bounds())
		if rect.Empty() {
			continue
		}
		const height = 48
		steps := int(math.Ceil(height * float64(rect.Dx()) / float64(rect.Dy()) / 8))
		width := steps * 8
		crop := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.BiLinear.Scale(crop, crop.Bounds(), src, rect, draw.Src, nil)
		out, err := r.recognizer.runFloat(ctx, "x", []int64{1, 3, height, int64(width)}, bgrPlanes(crop, true), []string{"fetch_name_0"}, []int{steps * len(tinyClasses)}, []int64{1, int64(steps), int64(len(tinyClasses))})
		if err != nil {
			return completion{}, err
		}
		box.text = decodeLine(out[0])
		if box.text != "" {
			lines = append(lines, box)
		}
	}
	return completion{text: readingOrder(lines), reason: "stop"}, nil
}

// Consume the score map. Join pixels across a one-pixel gap, as RapidOCR's 2×2 dilation does.
func detectLines(scores []float32, w int, sx, sy float64) []textLine {
	h := len(scores) / w
	var boxes []textLine
	var queue []int
	for i, score := range scores {
		if score <= 0.3 {
			continue
		}
		queue = append(queue[:0], i)
		scores[i] = 0
		sum := float64(score)
		minX, maxX, minY, maxY := w, 0, h, 0
		for j := 0; j < len(queue); j++ {
			x, y := queue[j]%w, queue[j]/w
			minX, maxX = min(minX, x), max(maxX, x)
			minY, maxY = min(minY, y), max(maxY, y)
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
		left, right := float64(minX)*sx, float64(maxX)*sx
		top, bottom := float64(minY)*sy, float64(maxY)*sy
		// The dilation also adds a detector pixel to each box's right and bottom.
		width, height := right-left+sx, bottom-top+sy
		if width < 3*sx || height < 3*sy {
			continue
		}
		// Expand both ends by 1.6 times the area divided by the perimeter.
		extra := 1.6 * width * height / (width + height)
		x, y := (left+right+sx)/2, (top+bottom+sy)/2
		boxes = append(boxes, textLine{x: x, y: y, w: width + extra, h: height + extra})
	}
	return boxes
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
		for n < len(lines) && lines[n].y-lines[0].y < lines[n].h/3 {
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
