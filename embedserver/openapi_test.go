package embedserver

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kennembed/internal/apps"
	"go.kenn.io/kennembed/internal/embedtest"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/daemon"
	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/provenance"
)

var updateOpenAPI = flag.Bool("update-openapi", false, "rewrite the kennembed HTTP contract")

// Infer the wire shapes from the handlers' types. Raw input and embedding
// fields each carry two encodings that Go's static types cannot distinguish.
func wireSchema(t *testing.T, value any) *jsonschema.Schema {
	t.Helper()
	type schema = jsonschema.Schema
	s, err := jsonschema.ForType(reflect.TypeOf(value), &jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*schema{
			reflect.TypeFor[[]byte](): {Type: "string", Format: "byte"},
			reflect.TypeFor[json.RawMessage](): {OneOf: []*schema{
				{Type: "string"}, {Type: "array", Items: &schema{Type: "string"}, MinItems: new(1)},
			}},
			reflect.TypeFor[any](): {OneOf: []*schema{
				{Type: "string", Format: "byte"}, {Type: "array", Items: &schema{Type: "number"}},
			}},
		},
	})
	require.NoError(t, err)
	// The handlers require non-empty input lists and always return arrays.
	for _, name := range []string{"inputs", "boxes", "models", "data"} {
		if field := s.Properties[name]; field != nil {
			field.Type, field.Types = "array", nil
		}
	}
	if dims := s.Properties["dimensions"]; dims != nil {
		dims.Minimum = new(0.0)
	}
	if format := s.Properties["encoding_format"]; format != nil {
		format.Enum = []any{"", "float", "base64"}
	}
	switch value.(type) {
	case chatRequest:
		model := s.Properties["model"]
		for _, spec := range readers {
			model.Enum = append(model.Enum, spec.name)
		}
		s.Properties["max_completion_tokens"].Minimum = new(1.0)
		messages := s.Properties["messages"]
		messages.Type, messages.Types = "array", nil
		messages.MinItems, messages.MaxItems = new(1), new(1)
		messages.Items.Properties["role"].Enum = []any{"user"}
		textPart, imagePart := wireSchema(t, chatPart{}), wireSchema(t, chatPart{})
		delete(textPart.Properties, "image_url")
		delete(imagePart.Properties, "text")
		textPart.Properties["type"].Enum = []any{"text"}
		imagePart.Properties["type"].Enum = []any{"image_url"}
		messages.Items.Properties["content"] = &schema{Type: "array", PrefixItems: []*schema{textPart, imagePart}, MinItems: new(2), MaxItems: new(2)}
	case chatPart:
		s.Properties["text"] = &schema{Type: "string"}
		s.Properties["type"].Enum = []any{"text", "image_url"}
		s.OneOf = []*schema{
			{Properties: map[string]*schema{"type": {Enum: []any{"text"}}}, Required: []string{"text"}},
			{Properties: map[string]*schema{"type": {Enum: []any{"image_url"}}}, Required: []string{"image_url"}},
		}
	case sampleRequest:
		s.Required = []string{"App"}
		s.Properties["App"].Enum = []any{"agentsview", "msgvault", "docbank", "kata"}
	case []lab.Document:
		s.Type, s.Types = "array", nil
	case lab.Request:
		s.Required = []string{"Model"}
	case request:
		s.Required = []string{"input"}
	case kitRequest:
		// The shared decoder also serves OpenAI requests outside kennembed.
		delete(s.Properties, "input")
		delete(s.Properties, "input_type")
		s.Required = []string{"model", "inputs"}
		s.Properties["inputs"].MinItems = new(1)
		input := s.Properties["inputs"].Items
		input.Properties["role"].Enum = []any{"query", "document"}
		input.Required = []string{"role"}
		input.OneOf = []*schema{
			{Required: []string{"text"}, Not: &schema{AnyOf: []*schema{{Required: []string{"media_type"}}, {Required: []string{"data"}}}}},
			{Required: []string{"media_type", "data"}, Not: &schema{Required: []string{"text"}}},
		}
	case embedclient.FaceRequest:
		s.Properties["boxes"].MinItems = new(1)
		s.Properties["boxes"].MaxItems = new(embedclient.MaxFaceBoxes)
	case kitResponse:
		delete(s.Properties, "object")
	case pingResponse:
		s.Required = []string{"ok", "service", "version", "pid", "pressure"}
	}
	return s
}

func (*fakeEngine) chat(context.Context, readerSpec, string, []byte, int) (completion, error) {
	return completion{"red, blue", "stop", 5, 3}, nil
}

func TestKennembedOpenAPI(t *testing.T) {
	t.Setenv("OLLAMA_MODELS", t.TempDir())
	embedtest.AgentsView(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embeddings/generations":
			w.WriteHeader(http.StatusNotImplemented)
		case "/sessions":
			_, _ = w.Write([]byte(`{"sessions":[{"id":"demo"}]}`))
		case "/sessions/demo/messages":
			_, _ = w.Write([]byte(`{"messages":[{"role":"assistant","content":"Shorter vectors"},{"role":"user","content":"Save space"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	engine := &faceEngine{fakeEngine: &fakeEngine{dims: 2}, runFace: func(context.Context, image.Image, embedclient.FaceBox) ([]float32, error) {
		return []float32{1, 0}, nil
	}}
	build := provenance.Info{SchemaVersion: provenance.SchemaVersion, Version: "1.2.3"}
	_, record, done := startServeWithOptions(t, ctx, Options{DataDir: t.TempDir(), Build: build}, engine, daemon.Endpoint.ListenContext)
	defer func() {
		cancel()
		require.NoError(t, <-done)
	}()
	var preview bytes.Buffer
	require.NoError(t, png.Encode(&preview, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	face := embedclient.FaceRequest{Image: preview.Bytes(), Boxes: []embedclient.FaceBox{{Width: 1, Height: 1}}}
	faceJSON, err := json.Marshal(face)
	require.NoError(t, err)

	model := filepath.Join(t.TempDir(), "fixture.gguf")
	require.NoError(t, os.WriteFile(model, []byte("GGUF"), 0600))
	trial, err := json.Marshal(map[string]string{"Model": model})
	require.NoError(t, err)
	type object = map[string]any
	content := func(s *jsonschema.Schema) object {
		return object{"application/json": object{"schema": s}}
	}
	plain := object{"text/plain": object{"schema": object{"type": "string"}}}
	paths := object{}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, tc := range []struct {
		path    string
		in, out any
		body    string
	}{
		{"/api/ping", nil, pingResponse{}, ""},
		{"/api/models", nil, []lab.ModelInfo{}, ""},
		{"/api/benchmark", lab.Request{}, lab.Result{}, string(trial)},
		{"/api/setup", nil, setupInfo{}, ""},
		{"/api/activity", nil, lab.Activity{}, ""},
		{"/api/samples", sampleRequest{}, []lab.Document{}, `{"App":"agentsview"}`},
		{"/v1/models", nil, modelsResponse{}, ""},
		{"/v1/models/{id}", nil, pairResponse{}, ""},
		{"/v1/embed", kitRequest{}, kitResponse{}, `{"model":"nomic-embed-text","inputs":[{"role":"query","text":"hello"}]}`},
		{"/v1/embeddings", request{}, response{}, `{"input":"hello"}`},
		{chatPath, chatRequest{}, chatResponse{}, chatBody},
		{"/v1/faces", face, embedclient.FaceResponse{}, string(faceJSON)},
	} {
		method := http.MethodGet
		out := wireSchema(t, tc.out)
		success := object{"description": "Success", "content": content(out)}
		responses := object{"200": success}
		op := object{"responses": responses}
		switch tc.in.(type) {
		case kitRequest, request:
			success["headers"] = object{embedclient.BatchItemsHeader: object{"schema": object{"type": "integer", "minimum": 1}}}
		}
		if tc.in != nil {
			method = http.MethodPost
			failure := plain
			if tc.path == chatPath {
				failure = content(wireSchema(t, kitError{}))
				responses["424"] = object{"description": "Model unavailable", "content": failure}
				responses["415"] = object{"description": "Unsupported media type or unreadable image", "content": failure}
			}
			if _, ok := tc.in.(kitRequest); ok {
				failure = content(wireSchema(t, kitError{}))
				responses["409"] = object{"description": "The requested vector space no longer matches the configured pair", "content": failure}
				responses["424"] = object{"description": "Model unavailable", "content": failure}
			}
			switch tc.in.(type) {
			case sampleRequest:
				responses["424"] = object{"description": "App sample unavailable", "content": failure}
			case lab.Request:
				responses["409"] = object{"description": "Comparison already running", "content": failure}
				responses["424"] = object{"description": "Model unavailable", "content": failure}
			default:
				responses["413"] = object{"description": "Request exceeds a size or work limit", "content": failure}
				responses["429"] = object{"description": "Server at capacity", "content": failure, "headers": object{
					"Retry-After": object{"schema": object{"type": "integer", "minimum": 1}},
					"Server":      object{"schema": object{"type": "string", "enum": []string{"kennembed"}}},
				}}
			}
			responses["default"] = object{"description": "Request or inference error", "content": failure}
			in := wireSchema(t, tc.in)
			op["requestBody"] = object{"required": true, "content": content(in)}
			var body any
			require.NoError(t, json.Unmarshal([]byte(tc.body), &body))
			validateWire(t, in, body)
		}
		if tc.path == "/v1/models/{id}" {
			op["parameters"] = []object{{"in": "path", "name": "id", "required": true, "schema": object{"type": "string"}}}
			responses["404"] = object{"description": "Unknown model pair", "content": content(wireSchema(t, kitError{}))}
		}
		paths[tc.path] = object{strings.ToLower(method): op}
		req, err := http.NewRequestWithContext(ctx, method, record.Endpoint().BaseURL()+strings.Replace(tc.path, "{id}", nomicPair, 1), strings.NewReader(tc.body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		require.NoError(t, err)
		require.Contains(t, res.Header.Get("Content-Type"), "application/json", tc.path)
		var reply any
		err = json.NewDecoder(res.Body).Decode(&reply)
		require.NoError(t, res.Body.Close())
		require.Equal(t, http.StatusOK, res.StatusCode, tc.path)
		require.NoError(t, err, tc.path)
		validateWire(t, out, reply)
		if tc.path == "/api/ping" {
			assert.Equal(t, object{"schema_version": 1.0, "version": "1.2.3"}, reply.(object)["build"])
		}
		if tc.path == "/api/setup" {
			require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
			av := reply.(object)["Apps"].([]any)[0].(object)
			assert.Equal(t, "agentsview", av["App"])
			assert.Empty(t, av["Problem"], "a daemon without an index can still provide samples")
		}
		if tc.path == "/api/samples" {
			require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
			require.Equal(t, []any{object{"Title": "Untitled", "Text": "Shorter vectors"}, object{"Title": "Untitled", "Text": "Save space"}}, reply)
		}
	}
	// Local aliases use the same wire contract and admission limits.
	for _, name := range apps.Names() {
		for _, route := range []string{"/v1/embed", "/v1/embeddings"} {
			paths["/"+name+route] = object{"$ref": "#/paths/" + strings.ReplaceAll(route, "/", "~1")}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, record.Endpoint().BaseURL()+"/agentsview/v1/embeddings", strings.NewReader(`{"model":"nomic-embed-text","input":"sample"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	require.Equal(t, http.StatusOK, res.StatusCode)
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, record.Endpoint().BaseURL()+"/api/activity", nil)
	require.NoError(t, err)
	res, err = client.Do(req)
	require.NoError(t, err)
	var activity lab.Activity
	err = json.NewDecoder(res.Body).Decode(&activity)
	require.NoError(t, res.Body.Close())
	require.NoError(t, err)
	require.NotEmpty(t, activity.Hours)
	assert.Equal(t, int64(1), activity.Hours[len(activity.Hours)-1].Clients["agentsview / Nomic Text v1.5"].Vectors)
	doc, err := json.MarshalIndent(object{
		"openapi": "3.1.0", "info": object{"title": "kennembed", "version": embedlocal.Version}, "paths": paths,
		"components": object{"securitySchemes": object{"bearerAuth": object{"type": "http", "scheme": "bearer", "description": "Required on every request when the server has an API key."}}},
		"security":   []object{{}, {"bearerAuth": []string{}}},
	}, "", "  ")
	require.NoError(t, err)
	doc = append(doc, '\n')
	const path = "../openapi.json"
	if *updateOpenAPI {
		require.NoError(t, os.WriteFile(path, doc, 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), string(doc), "HTTP contract changed: run make openapi and review the diff")
}

func validateWire(t *testing.T, s *jsonschema.Schema, body any) {
	t.Helper()
	resolved, err := s.Resolve(nil)
	require.NoError(t, err)
	require.NoError(t, resolved.Validate(body))
}

func TestChatSchemaPartOrder(t *testing.T) {
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(chatBody), &body))
	resolved, err := wireSchema(t, chatRequest{}).Resolve(nil)
	require.NoError(t, err)
	require.NoError(t, resolved.Validate(body))

	messages := body["messages"].([]any)
	parts := messages[0].(map[string]any)["content"].([]any)
	text, photo := parts[0].(map[string]any), parts[1].(map[string]any)
	text["image_url"] = photo["image_url"]
	require.Error(t, resolved.Validate(body))
	delete(text, "image_url")
	photo["text"] = text["text"]
	require.Error(t, resolved.Validate(body))
	delete(photo, "text")
	parts[0], parts[1] = parts[1], parts[0]
	require.Error(t, resolved.Validate(body))
}
