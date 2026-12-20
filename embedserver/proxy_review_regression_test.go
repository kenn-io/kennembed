package embedserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/embedconfig"
)

type outageReviewBackend struct {
	mu               sync.Mutex
	calls            int
	started, release chan struct{}
	failure          error
}

func (b *outageReviewBackend) Encode(ctx context.Context, _ int, _ []embedclient.Input) ([][]float32, error) {
	b.mu.Lock()
	b.calls++
	n := b.calls
	b.mu.Unlock()
	if n == 1 {
		close(b.started)
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, b.failure
}

type isolateReviewBackend struct{ started, release chan struct{} }

func (b *isolateReviewBackend) Encode(ctx context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	if len(in) > 1 {
		for _, x := range in {
			if x.Data[0] == 1 {
				return nil, errors.New("one input invalid")
			}
		}
	}
	if in[0].Data[0] == 1 {
		close(b.started)
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, errors.New("one input invalid")
	}
	return [][]float32{{float32(in[0].Data[0]), 1}}, nil
}
func TestIndependentProxyLateInputDoesNotWaitForOtherInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &isolateReviewBackend{started: make(chan struct{}), release: make(chan struct{})}
		c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
		inputs := make([]embedclient.Input, 2)
		for i := range inputs {
			inputs[i] = embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte{byte(i + 1)}}
		}
		keys, _ := independentKeys("scope", "space", inputs, func(string) string { return "r1" })
		batch := make(chan error, 1)
		type result struct {
			vectors [][]float32
			err     error
		}
		target := make(chan result, 1)
		go func() { _, err := c.encode(t.Context(), 2, inputs, keys); batch <- err }()
		<-b.started
		go func() { v, err := c.encode(t.Context(), 2, inputs[1:], keys[1:]); target <- result{v, err} }()
		synctest.Wait()
		select {
		case got := <-target:
			require.NoError(t, got.err)
			require.Equal(t, [][]float32{{2, 1}}, got.vectors)
		default:
			t.Error("last input blocked by unrelated first input's retry")
		}
		close(b.release)
		require.ErrorContains(t, <-batch, "one input invalid")
	})
}

type boundedRetryBackend struct {
	mu                    sync.Mutex
	started, active, peak int
}

func (b *boundedRetryBackend) Encode(ctx context.Context, _ int, inputs []embedclient.Input) ([][]float32, error) {
	if len(inputs) > 1 {
		return nil, errors.New("ambiguous input failure")
	}
	b.mu.Lock()
	b.started++
	b.active++
	b.peak = max(b.peak, b.active)
	b.mu.Unlock()
	<-ctx.Done()
	b.mu.Lock()
	b.active--
	b.mu.Unlock()
	return nil, ctx.Err()
}

func TestIndependentProxyRetryConcurrencyAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &boundedRetryBackend{}
		c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
		inputs := make([]embedclient.Input, 9)
		for i := range inputs {
			inputs[i] = embedclient.Input{Role: embedconfig.RoleQuery, Text: fmt.Sprintf("synthetic-%d", i)}
		}
		keys, _ := independentKeys("scope", "space", inputs, nil)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := c.encode(ctx, 2, inputs, keys); done <- err }()
		synctest.Wait()
		b.mu.Lock()
		require.Equal(t, 8, b.started)
		require.Equal(t, 8, b.peak)
		b.mu.Unlock()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		synctest.Wait()
		b.mu.Lock()
		require.Equal(t, 0, b.active)
		require.Equal(t, 8, b.started)
		b.mu.Unlock()
		c.mu.Lock()
		require.Empty(t, c.flights)
		c.mu.Unlock()
	})
}

func TestIndependentProxyHTTPKeyIsolation(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	backend := &gatedIndependentBackend{}
	handler := func(model, revision string, b *gatedIndependentBackend) http.Handler {
		desc := proxyDescriptor()
		desc.Model.Name = model
		h, err := ProxyForIndependentInputs(b, ProxyOptions{Descriptor: desc, Cache: cache, AllowDocuments: true, Authorize: func(r *http.Request) (Principal, error) {
			return Principal{CacheScope: r.Header.Get("Authorization")}, nil
		}}, func(string) string { return revision })
		require.NoError(t, err)
		return h
	}
	base := handler("example", "r", backend)
	otherModel := handler("other", "r", backend)
	recipeBackend := &gatedIndependentBackend{distinct: true}
	otherRecipe := handler("example", " r ", recipeBackend)
	cases := []struct {
		h                               http.Handler
		scope, model, role, media, data string
	}{
		{base, "scope", "example", "query", "image/png", "AQ=="},
		{base, "other", "example", "query", "image/png", "AQ=="},
		{otherModel, "scope", "other", "query", "image/png", "AQ=="},
		{otherRecipe, "scope", "example", "query", "image/png", "AQ=="},
		{base, "scope", "example", "document", "image/png", "AQ=="},
		{base, "scope", "example", "query", "image/jpeg", "AQ=="},
		{base, "scope", "example", "query", "image/png", "Ag=="},
	}
	for i, tc := range cases {
		for range 2 {
			body := fmt.Sprintf(`{"model":%q,"inputs":[{"role":%q,"media_type":%q,"data":%q}]}`, tc.model, tc.role, tc.media, tc.data)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body))
			req.Header.Set("Authorization", tc.scope)
			w := httptest.NewRecorder()
			tc.h.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			if i == 3 {
				require.Equal(t, 1, recipeBackend.calls)
				require.Contains(t, w.Body.String(), "3,4")
			} else {
				expected := i + 1
				if i > 3 {
					expected--
				}
				require.Equal(t, expected, backend.calls)
				require.Contains(t, w.Body.String(), "1,2")
			}
		}
	}
}
