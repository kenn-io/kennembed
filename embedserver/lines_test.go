package embedserver

import (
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
	boxes := detectLines(scores, w, 2, 3)
	require.Len(t, boxes, 1)
	extra := 1.6 * 82 * 18 / 100
	require.Equal(t, textLine{x: 61, y: 21, w: 82 + extra, h: 18 + extra}, boxes[0])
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
	require.Equal(t, "one two\nthree four", readingOrder(lines))
	closeRows := []textLine{
		{x: 60, y: 15, h: 24.55, text: "one"},
		{x: 200, y: 15, h: 24.55, text: "two"},
		{x: 60, y: 27, h: 24.55, text: "three"},
		{x: 200, y: 27, h: 24.55, text: "four"},
	}
	require.Equal(t, "one two\nthree four", readingOrder(closeRows))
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
	boxes := detectLines(scores, 32, 1, 1)
	require.Len(t, boxes, 1)
}
