package embedserver

import (
	"bytes"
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
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/embedmodel"
)

func TestProxyLookupTwoClients(t *testing.T) {
	info, ok := embedlocal.TextInfoFor(embedlocal.Nemotron35Embed8BModel)
	require.True(t, ok)
	desc := proxyDescriptor()
	desc.Model.Name, desc.Model.Dimensions = info.Name, info.Dimensions
	desc.Roles = embedconfig.Roles{DocumentPrefix: info.DocumentPrefix, QueryPrefix: info.QueryPrefix}
	space, err := desc.VectorIdentity()
	require.NoError(t, err)
	cache := &testCache{data: map[VectorKey][]float32{}}
	backend := &recordingBackend{byLength: true}
	gateway := func(d embedmodel.Descriptor) http.Handler {
		h, err := Proxy(backend, ProxyOptions{
			Descriptor: d, Cache: cache, AllowDocuments: true,
			Authorize: func(r *http.Request) (Principal, error) {
				switch r.Header.Get("Authorization") {
				case "Bearer device-a", "Bearer device-b":
					return Principal{CacheScope: "shared", MaxInputs: 2}, nil
				case "Bearer guest":
					return Principal{CacheScope: "other", MaxInputs: 2}, nil
				default:
					return Principal{}, errors.New("unknown device")
				}
			},
		})
		require.NoError(t, err)
		return h
	}

	// LookupEncodeFunc hashes prepared text, including the document prefix.
	const tide = "The lighthouse keeper logged the tide."
	const fog = "Fog rolled in."
	first, second := info.DocumentPrefix+tide, info.DocumentPrefix+fog
	lookupBody := func(space string, role embedconfig.Role, texts ...string) string {
		var inputs []string
		for _, text := range texts {
			inputs = append(inputs, fmt.Sprintf(`{"role":%q,"sha256":"%x"}`, role, sha256.Sum256([]byte(text))))
		}
		return fmt.Sprintf(`{"model":%q,"dimensions":%d,"vector_space":%q,"inputs":[%s]}`,
			info.Name, info.Dimensions, space, strings.Join(inputs, ","))
	}
	proxy := gateway(desc)
	var requestsB atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer device-b" {
			requestsB.Add(1)
			assert.Equal(t, "/v1/lookup", r.RequestURI)
			assert.NotContains(t, fmt.Sprint(r.Header), tide)
			assert.NotContains(t, fmt.Sprint(r.Header), fog)
			body, ok := readBody(w, r, maxRequestBody)
			if !ok {
				return
			}
			assert.JSONEq(t, lookupBody(space, embedconfig.RoleDocument, second, first), string(body))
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

	// Each fill saves to its own store. B assigns the opposite local document IDs.
	a := fillLookup(t, client("device-a"), space, first, second)
	require.Equal(t, []string{first, second}, backendTexts(backend))
	require.NotEmpty(t, a[0])
	require.NotEmpty(t, a[1])
	require.Equal(t, float32(len(first)), a[0][0].Vector[0])
	require.Equal(t, float32(len(second)), a[1][0].Vector[0])
	b := fillLookup(t, client("device-b"), space, second, first)
	require.Equal(t, a[0], b[1])
	require.Equal(t, a[1], b[0])
	require.EqualValues(t, 1, requestsB.Load())
	require.Equal(t, 1, backend.calls)

	// Probe misses without filling them. The revised proxy shares the same cache.
	revised := desc
	revised.Model.Revision = "other-revision"
	otherSpace, err := revised.VectorIdentity()
	require.NoError(t, err)
	for _, tc := range []struct {
		name         string
		handler      http.Handler
		token, space string
		role         embedconfig.Role
		status       int
	}{
		{"scope", proxy, "guest", space, embedconfig.RoleDocument, 200},
		{"identity", gateway(revised), "device-a", otherSpace, embedconfig.RoleDocument, 200},
		{"role", proxy, "device-a", space, embedconfig.RoleQuery, 200},
		{"unauthorized", proxy, "unknown", space, embedconfig.RoleDocument, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := lookupBody(tc.space, tc.role, first)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/lookup", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			tc.handler.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code)
			if tc.status == http.StatusOK {
				assert.JSONEq(t, fmt.Sprintf(`{"model":%q,"data":[],"missing":[0]}`, info.Name), w.Body.String())
			}
		})
	}
}
