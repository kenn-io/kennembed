package apps

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kennembed/internal/embedtest"
	"go.kenn.io/kennembed/internal/lab"
)

func TestSample(t *testing.T) {
	embedtest.AgentsView(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sessions":
			assert.Equal(t, "24", r.URL.Query().Get("limit"))
			assert.Equal(t, "true", r.URL.Query().Get("include_one_shot"))
			fmt.Fprint(w, `{"sessions":[{"id":"deleted","deleted_at":"yesterday"},{"id":"private","secret_leak_count":1},{"id":"codex:demo","display_name":"|-","first_message":"Fix the build\nplease"},{"id":"second","display_name":"Named"}]}`)
		case "/sessions/codex:demo/messages":
			assert.Equal(t, "user,assistant", r.URL.Query().Get("roles"))
			assert.Equal(t, "16", r.URL.Query().Get("limit"))
			assert.Equal(t, "desc", r.URL.Query().Get("direction"))
			fmt.Fprintf(w, `{"messages":[
				{"role":"assistant","content":"A short answer"},
				{"role":"assistant","content":"private","has_thinking":true},
				{"role":"assistant","content":"private","has_tool_use":true},
				{"role":"user","content":"private","is_system":true},
				{"role":"user","content":"private","is_compact_boundary":true},
				{"role":"tool","content":"private"},
				{"role":"user","content":"%s"},
				{"role":"user","content":" A question "}
			]}`, strings.Repeat("a", 2049))
		case "/sessions/second/messages":
			assert.Equal(t, "true", r.URL.Query().Get("include_dialogue"))
			fmt.Fprint(w, `{"messages":[{"ordinal":7,"role":"assistant","content":"raw"},{"ordinal":6,"role":"user","content":"unclassified"}],"dialogue_text":{"7":"Visible"}}`)
		default:
			assert.Fail(t, "unexpected request", "%s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	docs, err := Sample(t.Context(), "agentsview")
	require.NoError(t, err)
	assert.Equal(t, []lab.Document{{Title: "Fix the build", Text: "A short answer"}, {Title: "Fix the build", Text: strings.Repeat("a", maxText)}, {Title: "Fix the build", Text: "A question"}, {Title: "Named", Text: "Visible"}}, docs)
}

func TestSampleRejectsRedirectsAndEmptyArchives(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			embedtest.AgentsView(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/sessions", r.URL.Path)
				w.Header().Set("Location", "/av/api/v1/redirected")
				w.WriteHeader(status)
				fmt.Fprint(w, `{"sessions":[],"error":"private"}`)
			}))
			docs, err := Sample(t.Context(), "agentsview")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private")
			assert.Empty(t, docs)
		})
	}
}

func TestCurrentReportsTheActiveIndex(t *testing.T) {
	embedtest.AgentsView(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/embeddings/generations", r.URL.Path)
		fmt.Fprint(w, `{"generations":[
			{"state":"retired","model":"old","dimension":8,"embedded":0},
			{"state":"active","model":"qwen3-embedding:4b","dimension":2560,"embedded":42,"search_endpoint":"http://127.0.0.1:11434/v1"}
		]}`)
	}))
	// A newer read-only mirror of another archive must not win.
	embedtest.AgentsViewMirror(t, http.NotFoundHandler())
	setup, err := Current(t.Context(), "agentsview")
	require.NoError(t, err)
	assert.Equal(t, Setup{Model: "qwen3-embedding:4b", Dimensions: 2560, Indexed: 42, Provider: Ollama}, setup)
}

// answers serves fixed JSON and fails on anything else the reader asks for.
func answers(t *testing.T, key string, replies map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != r.Header.Get("X-Api-Key") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply, ok := replies[r.Method+" "+r.URL.RequestURI()]
		if !assert.True(t, ok, "unexpected request %s %s", r.Method, r.URL) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, reply)
	})
}

func TestReadsEachApp(t *testing.T) {
	kataDir := func() string {
		dir := filepath.Join(os.Getenv("KATA_HOME"), "runtime", "0123456789ab")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		return dir
	}
	for _, tc := range []struct {
		name    string
		daemon  func() embedtest.Daemon
		key     string
		replies map[string]string
		setup   Setup
		docs    []lab.Document
	}{
		{
			"msgvault", func() embedtest.Daemon {
				return embedtest.Daemon{Dir: os.Getenv("MSGVAULT_HOME"), Metadata: map[string]string{"auth_fingerprint": "none"}}
			}, "",
			map[string]string{
				"GET /stats":                         `{"vector_search":{"active_generation":{"model":"nomic-embed-text","dimension":768,"message_count":9}}}`,
				"GET /embeddings/local":              `{"provider":"ollama"}`,
				"GET /messages?page=1&page_size=100": `{"messages":[{"id":3},{"id":2},{"id":1}]}`,
				"GET /messages/3":                    `{"subject":"Lunch","body_text":"At noon?"}`,
				"GET /messages/2":                    `{"subject":"Gone","body_text":"private","deleted_at":"2026-01-01T00:00:00Z"}`,
				"GET /messages/1":                    `{"conversation_title":"Team chat","body_text":"On my way"}`,
			},
			Setup{"nomic-embed-text", 768, 9, Ollama},
			[]lab.Document{{Title: "Lunch", Text: "Subject: Lunch\n\nAt noon?"}, {Title: "Team chat", Text: "On my way"}},
		},
		{
			"docbank", func() embedtest.Daemon {
				return embedtest.Daemon{Dir: os.Getenv("DOCBANK_HOME"), Metadata: map[string]string{"api_key": "local"}}
			}, "local",
			map[string]string{
				"GET /processing/local/status": `{"active":true,"provider":"local"}`,
				"POST /processing/local/lanes": `{"lanes":[{"input_kind":"rendition_chunk","model":"proposed"},{"input_kind":"rendition_chunk","existing":true,"model":"granite","dimensions":384}]}`,
				"GET /vault":                   `{"vault_id":"v"}`,
				"GET /documents?sort=modified_at&direction=desc&page_size=200": `{"items":[{"name":"photo.jpg"},{"name":"lease.pdf","active_renditions":[{"attachment_id":"a"}]},{"name":"plan.md","active_renditions":[{"attachment_id":"b"}]}]}`,
				"POST /renditions/windows":                                     `{"text":"Some text"}`,
			},
			Setup{"granite", 384, 0, Kennembed},
			[]lab.Document{{Title: "lease.pdf", Text: "Some text"}, {Title: "plan.md", Text: "Some text"}},
		},
		{
			"kata", func() embedtest.Daemon {
				return embedtest.Daemon{Dir: kataDir(), Ping: "/api/v1/ping", Unix: runtime.GOOS != "windows"}
			}, "",
			map[string]string{
				"GET /embeddings/local": `{"provider":"built_in","model":"granite","dimensions":384}`,
				"GET /health":           `{"embeddings":{"embedded":12}}`,
				"GET /issues?limit=256": `{"issues":[{"title":"Fix login","body":"It fails"},{"title":"Add export"}]}`,
			},
			Setup{"granite", 384, 12, Kennembed},
			[]lab.Document{{Title: "Fix login", Text: "Fix login\n\nIt fails"}, {Title: "Add export", Text: "Add export"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			embedtest.NoApps(t)
			_, err := Current(t.Context(), tc.name)
			require.ErrorIs(t, err, ErrNotRunning)

			d := tc.daemon()
			d.Service = tc.name
			d.Start(t, answers(t, tc.key, tc.replies))
			setup, err := Current(t.Context(), tc.name)
			require.NoError(t, err)
			assert.Equal(t, tc.setup, setup)
			docs, err := Sample(t.Context(), tc.name)
			require.NoError(t, err)
			assert.Equal(t, tc.docs, docs)
		})
	}
}

func TestSaysWhenAnAppNeedsAKey(t *testing.T) {
	embedtest.NoApps(t)
	embedtest.Daemon{Service: "msgvault", Dir: os.Getenv("MSGVAULT_HOME"), Metadata: map[string]string{"auth_fingerprint": "argon2id:v1:x"}}.Start(t, answers(t, "", nil))
	_, err := Current(t.Context(), "msgvault")
	assert.ErrorContains(t, err, "protected by a key")
}
