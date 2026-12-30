package embedserver

import (
	"context"
	"crypto/rand"
	"image"
	"io"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectLines(t *testing.T) {
	const w = 120
	scores := make([]float32, w*44)
	for y := 4; y <= 9; y++ {
		for x := 10; x <= 50; x++ {
			scores[y*w+x] = 0.9
			scores[(y+12)*w+x] = 0.4
		}
	}
	boxes, angle := detectLines(scores, w, 2, 3)
	require.Zero(t, angle)
	require.Len(t, boxes, 1)
	extra := 1.6 * 82 * 18 / 100
	require.Equal(t, textLine{x: 61, y: 21, w: 82 + extra, h: 18 + extra}, boxes[0])

	for x := 0; x <= 100; x++ {
		for y := 5; y <= 10; y++ {
			scores[(y+(x+5)/10)*w+x] = 1
			scores[(y+20)*w+x] = 1
			if x < 9 {
				scores[(y+28+x/4)*w+x] = 1
			}
		}
	}
	boxes, angle = detectLines(scores, w, 1, 1)
	require.Len(t, boxes, 3)
	require.InDelta(t, math.Atan(0.1), boxes[0].angle, 0.002)
	require.Zero(t, boxes[1].angle)
	require.Zero(t, boxes[2].angle)
	require.InDelta(t, math.Atan(0.1)/2, angle, 0.002)
	require.InDelta(t, 50.5, boxes[0].x, 0.2)
	require.InDelta(t, 13, boxes[0].y, 0.2)
	require.InDelta(t, 112.4, boxes[0].w, 0.5)
	require.InDelta(t, 17.3, boxes[0].h, 0.5)
}

func TestDecodeLine(t *testing.T) {
	steps := []rune{'A', 'A', 0, 'A', ' ', ' ', 'B'}
	scores := make([]float32, len(steps)*len(tinyClasses))
	for i, r := range steps {
		scores[i*len(tinyClasses)+slices.Index(tinyClasses, r)] = 0.9
	}
	require.Equal(t, "AA B", decodeLine(scores))
	for i := range scores {
		scores[i] /= 2
	}
	require.Empty(t, decodeLine(scores))
}

func TestReadingOrder(t *testing.T) {
	lines := []textLine{
		{x: 90, y: 31, h: 10, text: "four"},
		{x: 90, y: 9, h: 10, text: "two"},
		{x: 10, y: 30, h: 10, text: "three"},
		{x: 10, y: 11, h: 10, text: "one"},
	}
	require.Equal(t, "one two\nthree four", readingOrder(lines, 0))
	closeRows := []textLine{
		{x: 60, y: 15, h: 24.55, text: "one"},
		{x: 200, y: 15, h: 24.55, text: "two"},
		{x: 60, y: 27, h: 24.55, text: "three"},
		{x: 200, y: 27, h: 24.55, text: "four"},
	}
	require.Equal(t, "one two\nthree four", readingOrder(closeRows, 0))
	tilted := []textLine{{x: 900, y: 0, h: 24, text: "right"}, {x: 0, y: 16, h: 24, text: "left"}}
	require.Equal(t, "left right", readingOrder(tilted, -math.Pi/180))
}

func TestCancelDuringLineDecode(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	magic := rand.Text()
	var decoded *trackedPage
	image.RegisterFormat("cancel-during-decode", magic, func(io.Reader) (image.Image, error) {
		decoded = &trackedPage{Image: image.NewGray(image.Rect(0, 0, 32, 32))}
		cancel()
		return decoded, nil
	}, nil)
	_, err := new(lineReader).read(ctx, []byte(magic))
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, decoded.used)
}

type trackedPage struct {
	image.Image
	used bool
}

func (p *trackedPage) Bounds() image.Rectangle {
	p.used = true
	return p.Image.Bounds()
}

func TestLineWithDetectorGap(t *testing.T) {
	// A single missed column between letters shouldn't split a word.
	scores := make([]float32, 32*12)
	for y := 2; y < 10; y++ {
		for x := 2; x < 30; x++ {
			if x != 15 {
				scores[y*32+x] = 1
			}
		}
	}
	boxes, _ := detectLines(scores, 32, 1, 1)
	require.Len(t, boxes, 1)
}
