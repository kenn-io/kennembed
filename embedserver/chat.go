package embedserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"
)

const (
	chatPath      = "/v1/chat/completions"
	maxChatPixels = 4 << 20
	maxOCREdge    = 8192
)

type chatPart struct {
	Type     string  `json:"type"`
	Text     *string `json:"text,omitempty"`
	ImageURL *struct {
		URL string `json:"url"`
	} `json:"image_url,omitempty"`
}
type chatRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string     `json:"role"`
		Content []chatPart `json:"content"`
	} `json:"messages"`
	MaxCompletionTokens *int `json:"max_completion_tokens,omitempty"`
}

type chatChoice struct {
	Index   int `json:"index"`
	Message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"message"`
	FinishReason string `json:"finish_reason"`
}
type chatResponse struct {
	Object  string       `json:"object"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   struct {
		usage
		Completion int `json:"completion_tokens"`
	} `json:"usage"`
}

func chatImage(w http.ResponseWriter, url string, spec readerSpec) ([]byte, bool) {
	header, data, ok := strings.Cut(url, ",")
	if !ok || !strings.HasPrefix(header, "data:") {
		writeError(w, 400, "invalid_request", "expected an inline image")
		return nil, false
	}
	if header != "data:image/jpeg;base64" && header != "data:image/png;base64" {
		writeError(w, 415, "unsupported_media_type", "expected JPEG or PNG")
		return nil, false
	}
	if len(data) > base64.StdEncoding.EncodedLen(maxPairBytes) {
		writeError(w, 413, "input_too_long", "image exceeds byte limit")
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	cfg, format, decodeErr := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (decodeErr == nil && header != "data:image/"+format+";base64") {
		writeError(w, 400, "invalid_request", "invalid image")
		return nil, false
	}
	if decodeErr != nil || cfg.Height <= 0 || cfg.Width <= 0 {
		writeError(w, 415, "unsupported_content", errReaderInput.Error())
		return nil, false
	}
	edge := maxPairEdge
	if spec.name != visionModel {
		edge = maxOCREdge
	}
	if len(raw) > maxPairBytes || cfg.Width > edge || cfg.Height > edge || (spec.name == visionModel && cfg.Width > maxChatPixels/cfg.Height) {
		writeError(w, 413, "input_too_long", "image exceeds size limit")
		return nil, false
	}
	return raw, true
}

type chatEngine interface {
	chat(context.Context, readerSpec, string, []byte, int) (completion, error)
}

func serveChat(w http.ResponseWriter, r *http.Request, e engine, log io.Writer) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "invalid_request", "POST required")
		return
	}
	body, ok := readBody(w, r, maxRequestBody)
	if !ok {
		return
	}
	var req chatRequest
	if err := json.Unmarshal(body, &req, decodeOptions, json.RejectUnknownMembers(true)); err != nil {
		writeError(w, 400, "invalid_request", err.Error())
		return
	}
	spec, known := readerFor(req.Model)
	if !known || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
		writeError(w, 400, "invalid_request", "expected a supported reader model and one user message")
		return
	}
	parts := req.Messages[0].Content
	if len(parts) != 2 || parts[0].Type != "text" || parts[0].Text == nil || parts[0].ImageURL != nil || parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].Text != nil {
		writeError(w, 400, "invalid_request", "expected one text part followed by one image_url part")
		return
	}
	limit := 1024
	if req.MaxCompletionTokens != nil {
		if *req.MaxCompletionTokens <= 0 {
			writeError(w, 400, "invalid_request", "max_completion_tokens must be positive")
			return
		}
		limit = *req.MaxCompletionTokens
	}
	if writeLimitError(w, r, reserve(r.Context(), 1, 0)) {
		return
	}
	raw, ok := chatImage(w, parts[1].ImageURL.URL, spec)
	if !ok {
		return
	}
	text := *parts[0].Text
	if strings.ContainsRune(text, 0) {
		writeError(w, 400, "invalid_request", "prompt contains a NUL character")
		return
	}
	reader, ok := e.(chatEngine)
	if !ok {
		writeError(w, 424, "model_unavailable", "reader unavailable")
		return
	}
	result, err := reader.chat(r.Context(), spec, text, raw, limit)
	if err != nil {
		if r.Context().Err() != nil || writeLimitError(w, r, err) {
			return
		}
		if _, ok := errors.AsType[*modelLoadError](err); ok {
			_, _ = fmt.Fprintf(log, "inference failed: %v\n", err)
			writeError(w, 424, "model_unavailable", "model could not be loaded")
			return
		}
		switch {
		case errors.Is(err, errContextLength):
			writeError(w, 413, "context_length_exceeded", err.Error())
		case errors.Is(err, errReaderInput):
			writeError(w, 415, "unsupported_content", err.Error())
		default:
			_, _ = fmt.Fprintf(log, "inference failed: %v\n", err)
			writeError(w, 500, "internal_error", "reader inference failed")
		}
		return
	}
	choice := chatChoice{FinishReason: result.reason}
	choice.Message.Role, choice.Message.Content = "assistant", strings.ToValidUTF8(result.text, "�")
	out := chatResponse{Object: "chat.completion", Model: req.Model, Choices: []chatChoice{choice}}
	out.Usage.Prompt, out.Usage.Completion, out.Usage.Total = result.input, result.output, result.input+result.output
	data, err := json.Marshal(out)
	if err != nil {
		writeError(w, 500, "internal_error", "could not encode response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
