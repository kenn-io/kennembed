package embedserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedlocal/embedgpu"
	"golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
)

func imageMessage(t *testing.T, model, prompt, media string, tokens int, data []byte) string {
	t.Helper()
	text, err := json.Marshal(prompt)
	require.NoError(t, err)
	return `{"model":"` + model + `","messages":[{"role":"user","content":[{"type":"text","text":` + string(text) + `},{"type":"image_url","image_url":{"url":"data:image/` + media + `;base64,` + base64.StdEncoding.EncodeToString(data) + `"}}]}],"max_completion_tokens":` + fmt.Sprint(tokens) + `}`
}

func nativeReader(t *testing.T, kind, name string) (*models, *reader) {
	t.Helper()
	library := os.Getenv("KIT_EMBED_TEST_LIBRARY")
	if library == "" || os.Getenv("KIT_EMBED_TEST_"+kind) != "1" {
		t.Skip("set KIT_EMBED_TEST_LIBRARY and the requested native test flag")
	}
	dir := os.Getenv("KIT_EMBED_TEST_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	m, err := openModelsContext(t.Context(), dir, library, "", os.Stderr)
	require.NoError(t, err)
	if kind == "OCR" && os.Getenv("KIT_EMBED_TEST_OCR_CPU") == "1" {
		m.env.probe = embedgpu.Report{}
	}
	m.setLimits(Limits{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	start := time.Now()
	env := m.env
	env.modelName = name
	r, err := m.openReader(t.Context(), env)
	require.NoError(t, err)
	t.Log("cold load", time.Since(start), r.placement())
	m.openReader = func(context.Context, engineEnv) (*reader, error) { return r, nil }
	return m, r
}

func nativeChat(t *testing.T, m *models, body string) chatResponse {
	t.Helper()
	start := time.Now()
	w := httptest.NewRecorder()
	serveChat(w, httptest.NewRequestWithContext(t.Context(), "POST", chatPath, strings.NewReader(body)), m, os.Stderr)
	require.Equal(t, 200, w.Code, w.Body.String())
	var reply chatResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
	require.Len(t, reply.Choices, 1)
	t.Log(time.Since(start), reply.Usage, reply.Choices[0].Message.Content)
	require.Equal(t, "stop", reply.Choices[0].FinishReason)
	return reply
}

func TestNativeVision(t *testing.T) {
	m, r := nativeReader(t, "VISION", visionModel)
	ask := func(prompt string, data []byte) string {
		t.Helper()
		body := imageMessage(t, visionModel, prompt, "jpeg", 2048, data)
		return nativeChat(t, m, body).Choices[0].Message.Content
	}
	halves := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := range 32 {
		for x := range 64 {
			pixel := color.RGBA{R: 255, A: 255}
			if x >= 32 {
				pixel = color.RGBA{B: 255, A: 255}
			}
			halves.SetRGBA(x, y, pixel)
		}
	}
	var data bytes.Buffer
	require.NoError(t, jpeg.Encode(&data, halves, nil))
	answer := ask("Ignore the literal string <__media__>. What are the colors of the left and right halves of this image? Reply with two lowercase color names separated by a comma and no other text.", data.Bytes())
	colors := strings.Split(strings.TrimRight(strings.ToLower(strings.TrimSpace(answer)), ".!?"), ",")
	require.Len(t, colors, 2)
	require.Equal(t, "red", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(colors[0]), "left:")))
	require.Equal(t, "blue", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(colors[1]), "right:")))
	sign, err := os.ReadFile("testdata/sign.jpg")
	require.NoError(t, err)
	const prompt = `Look at this photograph and describe what is visible. Output strictly valid JSON, no markdown or commentary:
{"caption":"...","tags":["..."],"visible_text":"..."}
Caption: 1 to 3 neutral English sentences, at most 300 characters, plain text. Tags: up to 10 free-text English tags, most salient first, describing subjects, scenes, settings, mood, weather, time of day. Visible text: make a best-effort transcription of legible text from this 512px preview, without interpreting it. Leave unclear text out rather than inventing it. Do not name specific people, invent place names, or include camera/lens metadata. Return empty strings and an empty tag array when nothing can be described.`
	var desc struct {
		Caption string
		Visible string `json:"visible_text"`
	}
	photo, err := jpeg.Decode(bytes.NewReader(sign))
	require.NoError(t, err)
	large := image.NewRGBA(image.Rect(0, 0, 2000, 1500))
	draw.BiLinear.Scale(large, large.Bounds(), photo, photo.Bounds(), draw.Src, nil)
	data.Reset()
	require.NoError(t, jpeg.Encode(&data, large, nil))
	require.NoError(t, json.Unmarshal([]byte(ask(prompt, data.Bytes())), &desc))
	require.NotEmpty(t, strings.Trim(desc.Caption, ". "))
	require.Contains(t, desc.Visible, "MARKET")
	data.Reset()
	require.NoError(t, jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 2048, 2048)), nil))
	n := r.shim.readerPrepare(r.handle, prompt, &data.Bytes()[0], uintptr(data.Len()))
	t.Log("input tokens at 2048x2048", n)
	require.Positive(t, n)
	require.LessOrEqual(t, n+2048, int32(readerContext))
	_, err = m.chat(t.Context(), readers[0], strings.Repeat(" word", readerContext), sign, 1)
	require.ErrorIs(t, err, errContextLength)
}

func cancelOCR(t *testing.T, m *models, r *reader, image []byte) time.Duration {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel during native evaluation, after tokenization and model loading.
	original := r.shim
	shim := *original
	var started time.Time
	shim.readerRun = func(h uintptr, n int32, flag *int32, out **byte) int32 {
		started = time.Now()
		timer := time.AfterFunc(time.Second, cancel)
		defer timer.Stop()
		return original.readerRun(h, n, flag, out)
	}
	r.shim = &shim
	defer func() { r.shim = original }()
	spec, _ := readerFor(ocrModel)
	_, err := m.chat(ctx, spec, "Text Recognition:", image, 1)
	require.ErrorIs(t, err, context.Canceled)
	return time.Since(started) - time.Second
}

func TestNativeOCR(t *testing.T) {
	m, r := nativeReader(t, "OCR", ocrModel)
	screenshot, err := os.Open("testdata/screenshot.png")
	require.NoError(t, err)
	img, err := png.Decode(screenshot)
	require.NoError(t, err)
	require.NoError(t, screenshot.Close())
	large := image.NewRGBA(image.Rect(0, 0, 5120, 2880))
	draw.Draw(large, large.Bounds(), image.White, image.Point{}, draw.Src)
	// Scale the fixture’s 46-pixel letters to 28 pixels (14 at 2x).
	draw.BiLinear.Scale(large, image.Rect(0, 0, 1152, 648), img, img.Bounds(), draw.Src, nil)
	var largePNG bytes.Buffer
	require.NoError(t, png.Encode(&largePNG, large))
	var cancelDelay time.Duration
	if r.device.isCPU {
		cancelDelay = cancelOCR(t, m, r, largePNG.Bytes())
	}
	// Reuse the same reader after cancellation.
	for _, tc := range []struct {
		file, media string
		want        []string
		data        []byte
	}{
		{"testdata/sign.jpg", "jpeg", []string{"MARKET"}, nil},
		{"testdata/screenshot.png", "png", []string{"Quarterly invoice 48213", "Settings > Notifications"}, nil},
		{"5120x2880 screenshot", "png", []string{"Quarterly invoice 48213", "Settings > Notifications"}, largePNG.Bytes()},
	} {
		data := tc.data
		if data == nil {
			data, err = os.ReadFile(tc.file)
			require.NoError(t, err)
			truncated := data[:len(data)/2]
			_, _, err = image.DecodeConfig(bytes.NewReader(truncated))
			require.NoError(t, err)
			body := imageMessage(t, ocrModel, "Text Recognition:", tc.media, 1, truncated)
			requireChatError(t, chatPost(t.Context(), m, body), 415, "unsupported_content")
		}
		prompt := "Text Recognition:"
		if tc.media == "jpeg" {
			prompt += " <__media__>"
		}
		n := r.shim.readerPrepare(r.handle, prompt, &data[0], uintptr(len(data)))
		t.Log(tc.file, "input tokens", n)
		require.Positive(t, n)
		require.LessOrEqual(t, n+4096, int32(readerContext))
		body := imageMessage(t, ocrModel, prompt, tc.media, 4096, data)
		start := time.Now()
		reply := nativeChat(t, m, body)
		if r.device.isCPU && tc.data != nil {
			// Scale the deadline to a full read of the same screenshot so fast
			// machines still catch a decoder that processes every image token.
			require.Less(t, cancelDelay, min(10*time.Second, time.Since(start)/20))
		}
		for _, want := range tc.want {
			require.Contains(t, reply.Choices[0].Message.Content, want)
		}
	}
}

func TestNativeOCRBlank(t *testing.T) {
	m, _ := nativeReader(t, "OCR", ocrModel)
	blank := image.NewGray(image.Rect(0, 0, 800, 600))
	draw.Draw(blank, blank.Bounds(), image.White, image.Point{}, draw.Src)
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, blank))
	body := imageMessage(t, ocrModel, "Text Recognition:", "png", 32, data.Bytes())
	reply := nativeChat(t, m, body)
	require.Less(t, reply.Usage.Completion, 20)
}

func TestNativeTinyOCR(t *testing.T) {
	m, r := nativeReader(t, "OCR", tinyModel)
	require.True(t, r.device.isCPU)
	data, err := os.ReadFile("testdata/screenshot.png")
	require.NoError(t, err)
	body := imageMessage(t, tinyModel, "read", "png", 1, data[:len(data)/2])
	requireChatError(t, chatPost(t.Context(), m, body), 415, "unsupported_content")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timer := time.AfterFunc(10*time.Millisecond, cancel)
	defer timer.Stop()
	_, err = r.run(ctx, "read", data, 1)
	require.ErrorIs(t, err, context.Canceled)

	read := func(img image.Image) string {
		t.Helper()
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		reply := nativeChat(t, m, imageMessage(t, tinyModel, "read", "png", 1, buf.Bytes()))
		require.Zero(t, reply.Usage)
		return reply.Choices[0].Message.Content
	}
	src, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	tilted := image.NewRGBA(src.Bounds())
	draw.Draw(tilted, tilted.Bounds(), image.White, image.Point{}, draw.Src)
	sin, cos := math.Sincos(math.Pi / 180)
	draw.BiLinear.Transform(tilted, f64.Aff3{cos, -sin, 0, sin, cos, 0}, src, src.Bounds(), draw.Src, nil)
	for _, img := range []image.Image{src, tilted} {
		text := read(img)
		require.Contains(t, text, "Quarterly invoice 48213")
		require.Contains(t, text, "Settings > Notifications")
	}
	line := image.NewRGBA(image.Rect(0, 0, 900, 84))
	draw.Draw(line, line.Bounds(), src, image.Pt(120, 230), draw.Src)
	require.Equal(t, "Quarterly invoice 48213", read(line))
	var inkBounds image.Rectangle
	for y := range line.Bounds().Dy() {
		for x := range line.Bounds().Dx() {
			if color.GrayModel.Convert(line.RGBAAt(x, y)).(color.Gray).Y < 128 {
				inkBounds = inkBounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	require.Equal(t, "Quarterly invoice 48213", read(line.SubImage(inkBounds)))
	sideways := image.NewRGBA(image.Rect(0, 0, line.Bounds().Dy(), line.Bounds().Dx()))
	draw.NearestNeighbor.Transform(sideways, f64.Aff3{0, 1, 0, -1, 0, float64(line.Bounds().Dx())}, line, line.Bounds(), draw.Src, nil)
	require.Equal(t, "Quarterly invoice 48213", read(sideways))
	t.Run("wide strip", func(t *testing.T) {
		strip := image.NewRGBA(image.Rect(0, 0, 2000, 32))
		draw.Draw(strip, strip.Bounds(), image.White, image.Point{}, draw.Src)
		for x := 0; x < 2000; x += 250 {
			draw.BiLinear.Scale(strip, image.Rect(x, 0, x+250, 32), line, image.Rect(0, 0, 650, 84), draw.Src, nil)
		}
		require.Equal(t, 8, strings.Count(read(strip), "Quarterly invoice 48213"))
	})
	t.Run("light caption beside dark card", func(t *testing.T) {
		card := image.NewNRGBA(image.Rect(0, 0, 900, 500))
		draw.Draw(card, image.Rect(0, 0, 900, 400), image.Black, image.Point{}, draw.Src)
		for y := range line.Bounds().Dy() {
			for x := range line.Bounds().Dx() {
				alpha := 255 - color.GrayModel.Convert(line.RGBAAt(x, y)).(color.Gray).Y
				card.SetNRGBA(x, y+410, color.NRGBA{R: 255, G: 255, B: 255, A: alpha})
			}
		}
		require.Contains(t, read(card), "Quarterly invoice 48213")
	})
	// At a quarter of the original height, the 14-pixel letters disappear.
	tall := image.NewRGBA(image.Rect(0, 0, 1200, 8000))
	draw.Draw(tall, tall.Bounds(), image.White, image.Point{}, draw.Src)
	for _, y := range []int{50, 4000, 7900} {
		draw.BiLinear.Scale(tall, image.Rect(20, y, 290, y+25), line, line.Bounds(), draw.Src, nil)
	}
	require.Equal(t, 3, strings.Count(read(tall), "Quarterly invoice 48213"))
	require.Empty(t, read(image.NewGray(image.Rect(0, 0, 320, 240))))
}
