package embedserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
func TestIndependentProxyOutageDoesNotAmplify(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &outageReviewBackend{started: make(chan struct{}), release: make(chan struct{}), failure: &embedclient.APIError{StatusCode: http.StatusServiceUnavailable}}
		c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
		inputs := make([]embedclient.Input, 8)
		for i := range inputs {
			inputs[i] = embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte{byte(i + 1)}}
		}
		keys, _ := independentKeys("scope", "space", inputs, func(string) string { return "r1" })
		done := make(chan struct{}, 9)
		go func() { c.encode(t.Context(), 2, inputs, keys); done <- struct{}{} }()
		<-b.started
		for i := range inputs {
			go func(i int) { c.encode(t.Context(), 2, inputs[i:i+1], keys[i:i+1]); done <- struct{}{} }(i)
		}
		synctest.Wait()
		close(b.release)
		for range 9 {
			<-done
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.calls != 1 {
			t.Errorf("one failed upstream batch should not fan out during an outage: got %d calls", b.calls)
		}
	})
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
		inputs := make([]embedclient.Input, 8)
		for i := range inputs {
			inputs[i] = embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte{byte(i + 1)}}
		}
		keys, _ := independentKeys("scope", "space", inputs, func(string) string { return "r1" })
		batch := make(chan struct{}, 1)
		target := make(chan struct{}, 1)
		go func() { c.encode(t.Context(), 2, inputs, keys); batch <- struct{}{} }()
		<-b.started
		go func() { c.encode(t.Context(), 2, inputs[7:], keys[7:]); target <- struct{}{} }()
		synctest.Wait()
		select {
		case <-target:
		default:
			t.Error("last input blocked by unrelated first input's retry")
		}
		close(b.release)
		<-batch
	})
}

func TestIndependentProxyTransportAndCredentialsDoNotAmplify(t *testing.T) {
	for _, failure := range []error{&url.Error{Op: "Post", URL: "synthetic", Err: errors.New("transport")}, &embedclient.APIError{StatusCode: http.StatusUnauthorized}, &embedclient.APIError{StatusCode: http.StatusServiceUnavailable}} {
		t.Run(fmt.Sprintf("%T-%v", failure, failure), func(t *testing.T) {
			b := &outageReviewBackend{started: make(chan struct{}), release: make(chan struct{}), failure: failure}
			close(b.release)
			c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
			inputs := []embedclient.Input{{Text: "one"}, {Text: "two"}}
			keys, _ := independentKeys("scope", "space", inputs, nil)
			_, err := c.encode(t.Context(), 2, inputs, keys)
			require.Error(t, err)
			require.Equal(t, 1, b.calls)
		})
	}
}
func TestIndependentProxySixClientsMarkdownAndPrefix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{})}
		limits := make([]*atomicLimiter, 6)
		for i := range limits {
			limits[i] = &atomicLimiter{}
		}
		h, err := ProxyForIndependentInputs(b, ProxyOptions{Descriptor: proxyDescriptor(), Cache: &testCache{data: map[VectorKey][]float32{}}, Authorize: func(r *http.Request) (Principal, error) {
			for i, l := range limits {
				if r.Header.Get("Authorization") == fmt.Sprint(i) {
					return Principal{CacheScope: "scope", Requests: l}, nil
				}
			}
			return Principal{}, errors.New("bad token")
		}}, nil)
		require.NoError(t, err)
		done := make(chan int, 6)
		for i := range 6 {
			go func(i int) {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(`{"model":"example","inputs":[{"role":"query","text":"# Synthetic Markdown\ntext"}]}`))
				req.Header.Set("Authorization", fmt.Sprint(i))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				done <- w.Code
			}(i)
		}
		<-b.started
		synctest.Wait()
		close(b.release)
		for range 6 {
			require.Equal(t, 200, <-done)
		}
		for _, l := range limits {
			require.Equal(t, 1, l.count)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(`{"model":"example","inputs":[{"role":"query","text":"prefix: # Synthetic Markdown\ntext"}]}`))
		req.Header.Set("Authorization", "0")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code)
		require.Equal(t, 2, b.calls)
	})
}

type shortSingletonBackend struct{ calls int }

func (b *shortSingletonBackend) Encode(context.Context, int, []embedclient.Input) ([][]float32, error) {
	b.calls++
	return nil, nil
}

func TestIndependentProxySingletonWrongCount(t *testing.T) {
	b := &shortSingletonBackend{}
	c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
	inputs := []embedclient.Input{{Text: "synthetic"}}
	keys, _ := independentKeys("scope", "space", inputs, nil)
	_, err := c.encode(t.Context(), 2, inputs, keys)
	require.ErrorIs(t, err, errInvalidEmbedding)
	require.Equal(t, 1, b.calls)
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
		inputs := make([]embedclient.Input, 100)
		for i := range inputs {
			inputs[i] = embedclient.Input{Text: fmt.Sprintf("synthetic-%d", i)}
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
	handler := func(model, revision string) http.Handler {
		desc := proxyDescriptor()
		desc.Model.Name = model
		h, err := ProxyForIndependentInputs(backend, ProxyOptions{Descriptor: desc, Cache: cache, AllowDocuments: true, Authorize: func(r *http.Request) (Principal, error) {
			return Principal{CacheScope: r.Header.Get("Authorization")}, nil
		}}, func(string) string { return revision })
		require.NoError(t, err)
		return h
	}
	base := handler("example", "r")
	otherModel := handler("other", "r")
	otherRecipe := handler("example", " r ")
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
			require.Equal(t, i+1, backend.calls)
		}
	}
}
