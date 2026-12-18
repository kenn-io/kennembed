package agentsview

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kennembed/internal/embedtest"
)

func TestSample(t *testing.T) {
	embedtest.AgentsView(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sessions":
			assert.Equal(t, "8", r.URL.Query().Get("limit"))
			fmt.Fprint(w, `{"sessions":[{"id":"deleted","deleted_at":"yesterday"},{"id":"private","secret_leak_count":1},{"id":"codex:demo"},{"id":"second"}]}`)
		case "/sessions/codex:demo/messages":
			assert.Equal(t, "user,assistant", r.URL.Query().Get("roles"))
			assert.Equal(t, "32", r.URL.Query().Get("limit"))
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
	docs, err := Sample(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"A short answer", "A question", "Visible"}, docs)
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
			docs, err := Sample(t.Context())
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private")
			assert.Empty(t, docs)
		})
	}
}
