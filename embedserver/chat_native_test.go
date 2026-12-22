package embedserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/image/draw"
)

func imageMessage(t *testing.T, prompt string, data []byte) string {
	t.Helper()
	text, err := json.Marshal(prompt)
	require.NoError(t, err)
	return `{"model":"` + visionModel + `","messages":[{"role":"user","content":[{"type":"text","text":` + string(text) + `},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,` + base64.StdEncoding.EncodeToString(data) + `"}}]}],"max_completion_tokens":2048}`
}

func TestNativeVision(t *testing.T) {
	library := os.Getenv("KIT_EMBED_TEST_LIBRARY")
	if library == "" || os.Getenv("KIT_EMBED_TEST_VISION") != "1" {
		t.Skip("set KIT_EMBED_TEST_LIBRARY and KIT_EMBED_TEST_VISION=1")
	}
	m, err := openModelsContext(t.Context(), t.TempDir(), library, "", os.Stderr)
	require.NoError(t, err)
	m.setLimits(Limits{})
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	start := time.Now()
	r, err := m.openReader(t.Context(), m.env)
	require.NoError(t, err)
	t.Log("cold load", time.Since(start), r.device.placement())
	m.openReader = func(context.Context, engineEnv) (*reader, error) { return r, nil }
	ask := func(prompt string, data []byte) string {
		t.Helper()
		start := time.Now()
		w := httptest.NewRecorder()
		serveChat(w, httptest.NewRequestWithContext(t.Context(), "POST", chatPath, strings.NewReader(imageMessage(t, prompt, data))), m, os.Stderr)
		require.Equal(t, 200, w.Code, w.Body.String())
		var reply chatResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
		require.Len(t, reply.Choices, 1)
		t.Log(time.Since(start), reply.Usage, reply.Choices[0].Message.Content)
		require.Equal(t, "stop", reply.Choices[0].FinishReason)
		return reply.Choices[0].Message.Content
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
	t.Log("input tokens at pixel cap", n)
	require.Positive(t, n)
	require.LessOrEqual(t, n+2048, int32(readerContext))
	_, err = m.chat(t.Context(), strings.Repeat(" word", readerContext), sign, 1)
	require.ErrorIs(t, err, errContextLength)
}
