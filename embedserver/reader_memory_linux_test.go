package embedserver

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"runtime/debug"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/image/draw"
)

// Run alone so other native sessions don't contribute to the process RSS.
func TestNativeTinyOCRIdleMemory(t *testing.T) {
	m, _ := nativeReader(t, "OCR_MEMORY", tinyModel)
	data, err := os.ReadFile("testdata/screenshot.png")
	require.NoError(t, err)
	src, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	screen := image.NewRGBA(image.Rect(0, 0, 2880, 1800))
	draw.BiLinear.Scale(screen, screen.Bounds(), src, src.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, screen))
	body := imageMessage(t, tinyModel, "read", "png", 1, buf.Bytes())
	for range 3 {
		nativeChat(t, m, body)
	}

	debug.FreeOSMemory()
	stat, err := os.ReadFile("/proc/self/statm")
	require.NoError(t, err)
	var total, resident int64
	_, err = fmt.Sscan(string(stat), &total, &resident)
	require.NoError(t, err)
	require.Less(t, resident*int64(os.Getpagesize())>>20, int64(500), "idle RSS in MiB with the reader still loaded")
}
