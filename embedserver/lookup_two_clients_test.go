package embedserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/embedconfig"
	"go.kenn.io/kit/embedmodel"
)

type lookupBackend struct{ calls atomic.Int32 }

func (b *lookupBackend) Encode(_ context.Context, dims int, inputs []embedclient.Input) ([][]float32, error) {
	b.calls.Add(1)
	vectors := make([][]float32, len(inputs))
	for i := range inputs {
		vectors[i] = make([]float32, dims)
		vectors[i][0] = 1
	}
	return vectors, nil
}

func TestProxyLookupTwoClients(t *testing.T) {
	const passage = "The lighthouse keeper logged the tide."
	desc := embedmodel.Descriptor{
		Model: embedconfig.Model{
			Name: "maternion/Nemotron-3.5-Embed-8B-GGUF:Q4_K_M", Dimensions: 4096,
			Metric: embedconfig.MetricCosine, Normalization: embedconfig.NormalizationNone,
		},
		Roles: embedconfig.Roles{DocumentPrefix: "passage: ", QueryPrefix: "query: "},
	}
	space, err := desc.VectorIdentity()
	require.NoError(t, err)
	cache := &testCache{data: map[VectorKey][]float32{}}
	backend := &lookupBackend{}
	gateway := func(d embedmodel.Descriptor) http.Handler {
		h, err := Proxy(backend, ProxyOptions{
			Descriptor: d, Cache: cache, AllowDocuments: true,
			Authorize: func(r *http.Request) (Principal, error) {
				switch r.Header.Get("Authorization") {
				case "Bearer device-a", "Bearer device-b":
					return Principal{CacheScope: "shared", MaxInputs: 1}, nil
				case "Bearer guest":
					return Principal{CacheScope: "other", MaxInputs: 1}, nil
				default:
					return Principal{}, errors.New("unknown device")
				}
			},
		})
		require.NoError(t, err)
		return h
	}

	// LookupEncodeFunc takes the exact model input, including the prefix.
	prepared := desc.Roles.DocumentPrefix + passage
	digest := sha256.Sum256([]byte(prepared))
	lookupBody := func(space string, role embedconfig.Role) string {
		return fmt.Sprintf(`{"model":%q,"dimensions":%d,"vector_space":%q,"inputs":[{"role":%q,"sha256":"%x"}]}`,
			desc.Model.Name, desc.Model.Dimensions, space, role, digest)
	}
	proxy := gateway(desc)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			assert.Equal(t, "Bearer device-a", r.Header.Get("Authorization"))
			assert.Equal(t, "/v1/embed", r.RequestURI)
		case 2:
			assert.Equal(t, "Bearer device-b", r.Header.Get("Authorization"))
			assert.Equal(t, "/v1/lookup", r.RequestURI)
			assert.NotContains(t, fmt.Sprint(r.Header), passage)
			body, ok := readBody(w, r, maxRequestBody)
			if !ok {
				return
			}
			assert.JSONEq(t, lookupBody(space, embedconfig.RoleDocument), string(body))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := func(token string) *embedclient.Client {
		transport := server.Client().Transport.(*http.Transport).Clone()
		t.Cleanup(transport.CloseIdleConnections)
		c, err := embedclient.New(embedclient.Options{
			Model: desc.Model, Roles: desc.Roles, APIKey: token, HTTP: &http.Client{Transport: transport},
			Deployment: embedconfig.Deployment{API: embedconfig.APIKit, BaseURL: server.URL + "/v1"},
		})
		require.NoError(t, err)
		return c
	}

	// Finish A's write before B looks up the same passage.
	a, b := client("device-a"), client("device-b")
	want, err := a.EmbedTexts(t.Context(), embedconfig.RoleDocument, []string{passage})
	require.NoError(t, err)
	require.Len(t, want, 1)
	require.Len(t, want[0], desc.Model.Dimensions)
	require.EqualValues(t, 1, requests.Load())
	require.EqualValues(t, 1, backend.calls.Load())
	encode, err := b.LookupEncodeFunc(embedconfig.RoleDocument, space)
	require.NoError(t, err)
	got, err := encode(t.Context(), []string{prepared})
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.EqualValues(t, 2, requests.Load())
	require.EqualValues(t, 1, backend.calls.Load())

	// Probe misses directly so the client neither sends text nor fills them.
	// A new revision needs its own pinned proxy over the same cache.
	revised := desc
	revised.Model.Revision = "other-revision"
	otherSpace, err := revised.VectorIdentity()
	require.NoError(t, err)
	other := httptest.NewTLSServer(gateway(revised))
	t.Cleanup(other.Close)
	for _, tc := range []struct {
		name         string
		server       *httptest.Server
		token, space string
		role         embedconfig.Role
		status       int
	}{
		{"scope", server, "guest", space, embedconfig.RoleDocument, 200},
		{"identity", other, "device-a", otherSpace, embedconfig.RoleDocument, 200},
		{"role", server, "device-a", space, embedconfig.RoleQuery, 200},
		{"unauthorized", server, "unknown", space, embedconfig.RoleDocument, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := lookupBody(tc.space, tc.role)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, tc.server.URL+"/v1/lookup", strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "application/json")
			resp, err := tc.server.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tc.status, resp.StatusCode)
			if tc.status == http.StatusOK {
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				assert.JSONEq(t, fmt.Sprintf(`{"model":%q,"data":[],"missing":[0]}`, desc.Model.Name), string(data))
			}
			assert.EqualValues(t, 1, backend.calls.Load())
		})
	}
}
