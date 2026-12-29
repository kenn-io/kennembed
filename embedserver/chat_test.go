package embedserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

const chatBody = `{"model":"` + visionModel + `","messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/a9sAAAAASUVORK5CYII="}}]}]}`

const chatContentJSON = `[{"type":"text","text":"hello"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/a9sAAAAASUVORK5CYII="}}]`

func chatPost(ctx context.Context, m *models, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	serveChat(w, httptest.NewRequestWithContext(ctx, "POST", chatPath, strings.NewReader(body)), m, io.Discard)
	return w
}

func fakeReader(m *models) *hfShim {
	shim := &hfShim{
		readerPrepare: func(uintptr, string, *byte, uintptr) int32 { return 7 },
		readerRun: func(_ uintptr, _ int32, _ *int32, out **byte) int32 {
			*out = &[]byte("blue\x00")[0]
			return 1
		},
		readerClose: func(uintptr) {},
		free:        func(*byte) {},
	}
	m.openReader = func(context.Context, engineEnv) (*reader, error) {
		return &reader{shim: shim, freeModel: func() {}}, nil
	}
	return shim
}

func requireChatError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	require.Equal(t, status, w.Code)
	var body kitError
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, code, body.Error.Code)
	require.NotEmpty(t, body.Error.Message)
}

func chatRequestContext(t *testing.T, tokens int) (context.Context, func()) {
	t.Helper()
	a, err := newAdmission(Limits{MaxPendingTokens: tokens})
	require.NoError(t, err)
	work, err := a.begin()
	require.NoError(t, err)
	return context.WithValue(t.Context(), reservationKey{}, work), work.release
}

func TestChatDecode(t *testing.T) {
	m := openTestModels(t)
	defer func() { require.NoError(t, m.Close()) }()
	shim := fakeReader(m)
	shim.readerPrepare = func(_ uintptr, text string, _ *byte, _ uintptr) int32 {
		require.Equal(t, "read �", text)
		return 7
	}
	body := strings.Replace(chatBody, `"hello"`, `"ignored","text":"read \ud800"`, 1)
	for _, name := range []string{visionModel, ocrModel} {
		require.Equal(t, 200, chatPost(t.Context(), m, strings.Replace(body, visionModel, name, 1)).Code)
	}
}

func TestChatFailureLog(t *testing.T) {
	m := openTestModels(t)
	defer func() { require.NoError(t, m.Close()) }()
	check := func(model string, status int, code, detail string) {
		t.Helper()
		var log bytes.Buffer
		w := httptest.NewRecorder()
		serveChat(w, httptest.NewRequestWithContext(t.Context(), "POST", chatPath, strings.NewReader(strings.Replace(chatBody, visionModel, model, 1))), m, &log)
		requireChatError(t, w, status, code)
		require.NotContains(t, w.Body.String(), detail)
		require.Equal(t, "inference failed: "+detail+"\n", log.String())
	}
	for _, name := range []string{visionModel, ocrModel} {
		m.openReader = func(context.Context, engineEnv) (*reader, error) { return nil, errors.New("load failed") }
		check(name, 424, "model_unavailable", "load failed")
		fakeReader(m).readerPrepare = func(uintptr, string, *byte, uintptr) int32 { return 0 }
		check(name, 500, "internal_error", "reader tokenization failed")
	}
}

func TestChat(t *testing.T) {
	m := openTestModels(t)
	m.setLimits(Limits{})
	defer func() { require.NoError(t, m.Close()) }()
	shim := fakeReader(m)
	sign, err := os.ReadFile("testdata/sign.jpg")
	require.NoError(t, err)
	require.Equal(t, 200, chatPost(t.Context(), m, imageMessage(t, visionModel, "read", "jpeg", 2048, sign)).Code)
	ctx, release := chatRequestContext(t, 6)
	w := chatPost(ctx, m, chatBody)
	release()
	requireChatError(t, w, 413, "input_too_long")
	ctx, release = chatRequestContext(t, 7)
	w = chatPost(ctx, m, chatBody)
	release()
	require.Equal(t, 200, w.Code)
	body := strings.TrimSuffix(chatBody, "}") + `,"max_completion_tokens":1}`
	w = chatPost(t.Context(), m, body)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"object":"chat.completion","model":"`+visionModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"blue"},"finish_reason":"length"}],"usage":{"prompt_tokens":7,"completion_tokens":1,"total_tokens":8}}`, w.Body.String())
	shim.readerRun = func(_ uintptr, _ int32, _ *int32, out **byte) int32 {
		*out = &[]byte("hi \xe2\x82\x00")[0]
		return 1
	}
	w = chatPost(t.Context(), m, body)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"object":"chat.completion","model":"`+visionModel+`","choices":[{"index":0,"message":{"role":"assistant","content":"hi �"},"finish_reason":"length"}],"usage":{"prompt_tokens":7,"completion_tokens":1,"total_tokens":8}}`, w.Body.String())
	shim.readerPrepare = func(uintptr, string, *byte, uintptr) int32 { return readerContext - 1 }
	require.Contains(t, chatPost(t.Context(), m, chatBody).Body.String(), `"finish_reason":"length"`)
	shim.readerPrepare = func(uintptr, string, *byte, uintptr) int32 { return -2 }
	w = chatPost(t.Context(), m, body)
	requireChatError(t, w, 413, "context_length_exceeded")
}

func TestChatUnreadableImage(t *testing.T) {
	m := openTestModels(t)
	defer func() { require.NoError(t, m.Close()) }()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 128, 128))))
	// Keep the PNG signature and IHDR, but omit the pixel data.
	body := imageMessage(t, ocrModel, "Text Recognition:", "png", 1, buf.Bytes()[:33])
	shim := fakeReader(m)
	shim.readerPrepare = func(uintptr, string, *byte, uintptr) int32 { return -1 }
	requireChatError(t, chatPost(t.Context(), m, body), 415, "unsupported_content")
	shim.readerPrepare = func(uintptr, string, *byte, uintptr) int32 { return -3 }
	requireChatError(t, chatPost(t.Context(), m, body), 500, "internal_error")
}

func TestChatReaderLimits(t *testing.T) {
	m := openTestModels(t)
	defer func() { require.NoError(t, m.Close()) }()
	fakeReader(m)
	for _, size := range []image.Point{{4097, 1}, {1, 4097}, {5120, 2880}, {2049, 2048}, {8193, 1}} {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewGray(image.Rectangle{Max: size})))
		body := imageMessage(t, visionModel, "read", "png", 1, buf.Bytes())
		require.Equal(t, 413, chatPost(t.Context(), m, body).Code, size)
		want := 200
		if size.X > 8192 {
			want = 413
		}
		require.Equal(t, want, chatPost(t.Context(), m, strings.Replace(body, visionModel, ocrModel, 1)).Code, size)
	}
}

func TestChatValidation(t *testing.T) {
	m := openTestModels(t)
	m.openReader = func(context.Context, engineEnv) (*reader, error) {
		require.FailNow(t, "unexpected load")
		return nil, nil
	}
	inline := func(width, height int) string {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height))))
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	withImages := func(urls ...string) string {
		parts := []any{map[string]string{"type": "text", "text": "read"}}
		for _, url := range urls {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
		}
		data, err := json.Marshal(parts)
		require.NoError(t, err)
		return strings.Replace(chatBody, chatContentJSON, string(data), 1)
	}
	content := func(value string) string { return strings.Replace(chatBody, chatContentJSON, value, 1) }
	imageBody := withImages(inline(1, 1))
	requireChatError(t, chatPost(t.Context(), m, withImages("data:image/png;base64,AAAA")), 415, "unsupported_content")
	requireChatError(t, chatPost(t.Context(), m, withImages("data:image/png;base64,!!!!")), 400, "invalid_request")
	requireChatError(t, chatPost(t.Context(), m, strings.Replace(chatBody, `"hello"`, `"first\u0000second"`, 1)), 400, "invalid_request")
	for _, tc := range []struct {
		body, field string
	}{
		{strings.TrimSuffix(chatBody, "}") + `,"response_format":{"type":"json_object"}}`, "response_format"},
		{strings.Replace(chatBody, `"role"`, `"name":"me","role"`, 1), "name"},
		{content(`[{"type":"text","text":"read","extra":1}]`), "extra"},
		{strings.Replace(imageBody, `"url"`, `"detail":"high","url"`, 1), "detail"},
		{strings.TrimSuffix(chatBody, "}") + `,"max_tokens":0,"max_completion_tokens":1}`, "max_tokens"},
		{strings.TrimSuffix(chatBody, "}") + `,"max_completion_tokens":-1}`, "max_completion_tokens"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			w := chatPost(t.Context(), m, tc.body)
			requireChatError(t, w, 400, "invalid_request")
		})
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"missing content", strings.Replace(chatBody, `,"content":`+chatContentJSON, "", 1), 400},
		{"null content", content("null"), 400},
		{"string content", content(`"hello"`), 400},
		{"missing image", content(`[{"type":"text","text":"read"}]`), 400},
		{"empty parts", content("[]"), 400},
		{"missing text", strings.Replace(imageBody, `"text":"read",`, "", 1), 400},
		{"null text", strings.Replace(imageBody, `"text":"read"`, `"text":null`, 1), 400},
		{"text after image", strings.Replace(imageBody, `]}`, `,{"type":"text","text":"end"}]}`, 1), 400},
		{"stream", strings.TrimSuffix(chatBody, "}") + `,"stream":true}`, 400},
		{"stream false", strings.TrimSuffix(chatBody, "}") + `,"stream":false}`, 400},
		{"image before text", content(`[{"type":"image_url","image_url":{"url":"` + inline(1, 1) + `"}},{"type":"text","text":"read"}]`), 400},
		{"wrong image type", strings.Replace(imageBody, `"type":"image_url"`, `"type":"text"`, 1), 400},
		{"model", strings.Replace(chatBody, visionModel, "other", 1), 400},
		{"zero tokens", strings.TrimSuffix(chatBody, "}") + `,"max_tokens":0}`, 400},
		{"role", strings.Replace(chatBody, "user", "system", 1), 400},
		{"remote", withImages("https://example.org/x.png"), 400},
		{"media", withImages("data:image/gif;base64,AAAA"), 415},
		{"broken", withImages(strings.Replace(inline(1, 1), "data:image/png;", "data:image/jpeg;", 1)), 400},
		{"two", withImages(inline(1, 1), inline(1, 1)), 400},
		{"edge", withImages(inline(maxPairEdge+1, 1)), 413},
		{"pixels", withImages(inline(2048, 2049)), 413},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.status, chatPost(t.Context(), m, tc.body).Code) })
	}
}

func TestChatAndTextShareConfiguredResidency(t *testing.T) {
	m := openTestModels(t)
	m.setLimits(Limits{MaxResidentModels: 2})
	defer func() { require.NoError(t, m.Close()) }()
	shim := fakeReader(m)
	started, release := make(chan struct{}), make(chan struct{})
	run := shim.readerRun
	shim.readerRun = func(h uintptr, n int32, flag *int32, out **byte) int32 {
		close(started)
		<-release
		return run(h, n, flag, out)
	}
	m.openText = func(context.Context, string, string, string) (*model, error) {
		return newModel(&closeCounter{}), nil
	}
	ctx, done := chatRequestContext(t, 0)
	result := make(chan int, 1)
	go func() { result <- chatPost(ctx, m, chatBody).Code }()
	<-started
	textCtx, textDone := chatRequestContext(t, 0)
	vectors, _, _, err := m.embedAllFor(textCtx, "org/other", 0, []string{"hello"})
	thirdCtx, thirdDone := chatRequestContext(t, 0)
	_, errBusySlot := m.getOrCreateTextSlot(thirdCtx, "org/third")
	thirdDone()
	textDone()
	close(release)
	require.Equal(t, 200, <-result)
	done()
	require.NoError(t, err)
	require.ErrorIs(t, errBusySlot, errBusy)
	require.Len(t, vectors, 1)
}

func TestChatReaderEviction(t *testing.T) {
	m := openTestModels(t)
	m.setLimits(Limits{})
	shim := fakeReader(m)
	var events []string
	shim.readerClose = func(uintptr) { events = append(events, "close reader") }
	m.openText = func(context.Context, string, string, string) (*model, error) {
		events = append(events, "open text")
		return newModel(&closeCounter{record: func(string) { events = append(events, "close text") }}), nil
	}
	chat := func() {
		ctx, release := chatRequestContext(t, 0)
		defer release()
		require.Equal(t, 200, chatPost(ctx, m, chatBody).Code)
	}
	chat()
	ctx, release := chatRequestContext(t, 0)
	_, err := m.textModelFor(ctx, "org/other")
	release()
	require.NoError(t, err)
	chat()
	require.NoError(t, m.Close())
	require.Equal(t, []string{"close reader", "open text", "close text", "close reader"}, events)
	m = openTestModels(t)
	m.setLimits(Limits{MaxResidentModels: 1})
	defer func() { require.NoError(t, m.Close()) }()
	fakeReader(m)
	original := m.openReader
	var loaded []string
	m.openReader = func(ctx context.Context, env engineEnv) (*reader, error) {
		loaded = append(loaded, env.modelName)
		return original(ctx, env)
	}
	for _, name := range []string{visionModel, ocrModel, visionModel} {
		ctx, release := chatRequestContext(t, 0)
		w := chatPost(ctx, m, strings.Replace(chatBody, visionModel, name, 1))
		release()
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"model":"`+name+`"`)
		require.Len(t, m.textSlots, 1)
		require.Contains(t, m.textSlots, name)
		require.NotNil(t, m.textSlots[name].reader)
	}
	require.Equal(t, []string{visionModel, ocrModel, visionModel}, loaded)
}

func TestChatCancellationHoldsReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := openTestModels(t)
		m.setLimits(Limits{MaxGPUBatches: 2})
		defer func() { require.NoError(t, m.Close()) }()
		shim := fakeReader(m)
		entered := make(chan *int32, 2)
		release := make(chan struct{})
		run := shim.readerRun
		shim.readerRun = func(h uintptr, n int32, flag *int32, out **byte) int32 {
			entered <- flag
			<-release
			return run(h, n, flag, out)
		}
		done := make(chan error, 2)
		start := func(ctx context.Context) {
			go func() { _, err := m.chat(ctx, readers[0], "hello", nil, 1); done <- err }()
		}
		ctx, cancel := context.WithCancel(t.Context())
		start(ctx)
		flag := <-entered
		cancel()
		start(t.Context())
		synctest.Wait()
		require.Equal(t, int32(1), atomic.LoadInt32(flag))
		require.Empty(t, done)
		require.Empty(t, entered)
		require.Len(t, m.gpu, 1)
		release <- struct{}{}
		require.ErrorIs(t, <-done, context.Canceled)
		<-entered
		close(release)
		require.NoError(t, <-done)
	})
}
