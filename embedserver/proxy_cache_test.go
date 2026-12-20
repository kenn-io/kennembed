package embedserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/embedconfig"
	"go.kenn.io/kit/embedmodel"
)

type gatedIndependentBackend struct {
	mu      sync.Mutex
	calls   int
	seen    []embedclient.Input
	started chan struct{}
	release chan struct{}
}

func TestIndependentProxyUncertifiedMediaPreservesUnsupportedError(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	h, err := ProxyForIndependentInputs(errorBackend{embedmodel.ErrUnsupportedContent}, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, nil)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(`{"model":"example","inputs":[{"role":"query","media_type":"image/png","data":"c3ludGhldGlj"}]}`)))
	require.Equal(t, http.StatusUnsupportedMediaType, w.Code, w.Body.String())
}

func (b *gatedIndependentBackend) Encode(ctx context.Context, _ int, inputs []embedclient.Input) ([][]float32, error) {
	b.mu.Lock()
	b.calls++
	b.seen = append(b.seen, inputs...)
	b.mu.Unlock()
	if b.started != nil {
		select {
		case b.started <- struct{}{}:
		default:
		}
	}
	if b.release != nil {
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	out := make([][]float32, len(inputs))
	for i := range out {
		out[i] = []float32{1, 2}
	}
	return out, nil
}
func TestIndependentProxyTwentyOverlappingPNGInputsOrderedAndWarm(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{})}
	c := &proxyCoordinator{cache: cache, backend: b, flights: map[VectorKey]*proxyFlight{}}
	input := embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("synthetic png")}
	keys, ok := independentKeys("scope", "space", []embedclient.Input{input, input}, func(string) string { return "r1" })
	require.True(t, ok)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := c.encode(context.Background(), 2, []embedclient.Input{input, input}, keys)
			if err != nil {
				errs <- err
				return
			}
			if len(v) != 2 || v[0][0] != 1 || v[1][1] != 2 {
				errs <- fmt.Errorf("bad result: %v", v)
			}
		}()
	}
	<-b.started
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		count := c.flights[keys[0]].waiters
		c.mu.Unlock()
		if count == 20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiters did not join")
		}
		runtime.Gosched()
	}
	close(b.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	_, err := c.encode(t.Context(), 2, []embedclient.Input{input}, keys[:1])
	require.NoError(t, err)
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Equal(t, 1, b.calls)
	require.Len(t, b.seen, 1)
}
func TestIndependentProxyWarmTextAndAdmission(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &gatedIndependentBackend{}
	limiter := &countingLimiter{limit: 2}
	h, err := ProxyForIndependentInputs(b, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(r *http.Request) (Principal, error) {
		if r.Header.Get("Authorization") == "bad" {
			return Principal{}, errors.New("bad")
		}
		return Principal{CacheScope: "scope", Requests: limiter}, nil
	}}, nil)
	require.NoError(t, err)
	body := `{"model":"example","inputs":[{"role":"query","text":"synthetic"}]}`
	for _, status := range []int{200, 200, 429} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
	}
	require.Equal(t, 1, b.calls)
}
func TestIndependentProxyKeysAndLastWaiterCancellation(t *testing.T) {
	text := embedclient.Input{Role: embedconfig.RoleQuery, Text: "sample"}
	media := embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("sample")}
	keys, ok := independentKeys("scope", "space", []embedclient.Input{text, media}, func(string) string { return "r1" })
	require.True(t, ok)
	require.NotEqual(t, keys[0], keys[1])
	require.Equal(t, keys[0].SHA256, keys[1].SHA256)
	_, ok = independentKeys("scope", "space", []embedclient.Input{text, media}, nil)
	require.False(t, ok)
	b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{})}
	c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := c.encode(ctx, 2, []embedclient.Input{media}, keys[1:]); done <- err }()
	<-b.started
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	close(b.release)
	_, err := c.encode(t.Context(), 2, []embedclient.Input{media}, keys[1:])
	require.NoError(t, err)
}

type delayedStoreCache struct {
	*testCache
	started chan struct{}
	release chan struct{}
}

func (c *delayedStoreCache) Store(_ context.Context, keys []VectorKey, vectors [][]float32) {
	close(c.started)
	<-c.release
	c.testCache.Store(context.Background(), keys, vectors)
}
func TestIndependentProxyRetryWaitsForDelayedStoreAndRechecksCache(t *testing.T) {
	cache := &delayedStoreCache{testCache: &testCache{data: map[VectorKey][]float32{}}, started: make(chan struct{}), release: make(chan struct{})}
	b := &gatedIndependentBackend{}
	c := &proxyCoordinator{cache: cache, backend: b, flights: map[VectorKey]*proxyFlight{}}
	in := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}}
	keys, _ := independentKeys("scope", "space", in, nil)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { _, err := c.encode(ctx, 2, in, keys); first <- err }()
	<-cache.started
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	second := make(chan error, 1)
	go func() { _, err := c.encode(t.Context(), 2, in, keys); second <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		f := c.flights[keys[0]]
		joined := f != nil && f.waiters == 1
		c.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retry did not wait for store")
		}
		runtime.Gosched()
	}
	close(cache.release)
	require.NoError(t, <-second)
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Equal(t, 1, b.calls)
}
func TestIndependentProxyUncertifiedMixedBatchWarmsTextLookup(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &gatedIndependentBackend{}
	h, err := ProxyForIndependentInputs(b, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, nil)
	require.NoError(t, err)
	body := `{"model":"example","inputs":[{"role":"query","text":"synthetic"},{"role":"query","media_type":"image/png","data":"c3ludGhldGlj"}]}`
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body)))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Len(t, b.seen, 2)
	space, err := proxyDescriptor().VectorIdentity()
	require.NoError(t, err)
	key := VectorKey{Scope: "scope", Space: space, Role: embedconfig.RoleQuery, SHA256: embedclient.HashText("synthetic")}
	got, err := cache.Lookup(t.Context(), []VectorKey{key})
	require.NoError(t, err)
	require.Equal(t, []float32{1, 2}, got[0])
}
func TestIndependentProxyCacheErrorsAndRetry(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}, err: errors.New("synthetic failure")}
	b := &gatedIndependentBackend{}
	c := &proxyCoordinator{cache: cache, backend: b, flights: map[VectorKey]*proxyFlight{}}
	in := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}}
	keys, _ := independentKeys("scope", "space", in, nil)
	_, err := c.encode(t.Context(), 2, in, keys)
	require.Error(t, err)
	require.Zero(t, b.calls)
	cache.mu.Lock()
	cache.err = nil
	cache.result = [][]float32{{0, 0}}
	cache.mu.Unlock()
	_, err = c.encode(t.Context(), 2, in, keys)
	require.ErrorIs(t, err, errInvalidCache)
	cache.mu.Lock()
	cache.result = nil
	cache.mu.Unlock()
	_, err = c.encode(t.Context(), 2, in, keys)
	require.NoError(t, err)
	require.Equal(t, 1, b.calls)
}

type atomicLimiter struct {
	mu    sync.Mutex
	count int
}

func (l *atomicLimiter) Allow() bool { l.mu.Lock(); defer l.mu.Unlock(); l.count++; return true }
func TestIndependentProxySixClientsTwentyPNGUps(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{})}
	limiters := make([]*atomicLimiter, 6)
	for i := range limiters {
		limiters[i] = &atomicLimiter{}
	}
	h, err := ProxyForIndependentInputs(b, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(r *http.Request) (Principal, error) {
		for i, l := range limiters {
			if r.Header.Get("Authorization") == fmt.Sprint(i) {
				return Principal{CacheScope: "scope", Requests: l}, nil
			}
		}
		return Principal{}, errors.New("unknown token")
	}}, func(media string) string {
		if media == "image/png" {
			return "r1"
		}
		return ""
	})
	require.NoError(t, err)
	body := `{"model":"example","inputs":[{"role":"query","media_type":"image/png","data":"c3ludGhldGlj"}]}`
	var wg sync.WaitGroup
	results := make(chan string, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body))
			req.Header.Set("Authorization", fmt.Sprint(i%6))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 200 {
				results <- w.Body.String()
			}
		}()
	}
	<-b.started
	deadline := time.Now().Add(5 * time.Second)
	for {
		count := 0
		for _, l := range limiters {
			l.mu.Lock()
			count += l.count
			l.mu.Unlock()
		}
		if count == 20 {
			break
		}
		if time.Now().After(deadline) {
			close(b.release)
			wg.Wait()
			t.Fatal("requests were not admitted")
		}
		runtime.Gosched()
	}
	close(b.release)
	wg.Wait()
	close(results)
	for result := range results {
		t.Error(result)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Len(t, b.seen, 1)
}

func TestIndependentProxyInitiatorCancellationDoesNotCancelWaiter(t *testing.T) {
	b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{})}
	c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
	in := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}}
	keys, _ := independentKeys("scope", "space", in, nil)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { _, err := c.encode(ctx, 2, in, keys); first <- err }()
	<-b.started
	go func() { _, err := c.encode(t.Context(), 2, in, keys); second <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		f := c.flights[keys[0]]
		joined := f != nil && f.waiters == 2
		c.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			close(b.release)
			t.Fatal("second caller did not join")
		}
		runtime.Gosched()
	}
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	close(b.release)
	require.NoError(t, <-second)
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Equal(t, 1, b.calls)
}

type independentValueBackend struct {
	calls  int
	inputs int
}

func (b *independentValueBackend) Encode(ctx context.Context, _ int, inputs []embedclient.Input) ([][]float32, error) {
	if ctx.Value(syntheticContextKey{}) != nil {
		return nil, errors.New("caller value leaked")
	}
	b.calls++
	b.inputs += len(inputs)
	out := make([][]float32, len(inputs))
	for i, in := range inputs {
		out[i] = []float32{float32(len(in.Text)), 1}
	}
	return out, nil
}

type syntheticContextKey struct{}

func TestIndependentProxyMixedHitsDuplicatesAndCallerValueIsolation(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &independentValueBackend{}
	c := &proxyCoordinator{cache: cache, backend: b, flights: map[VectorKey]*proxyFlight{}}
	in := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "one"}, {Role: embedconfig.RoleQuery, Text: "longer"}, {Role: embedconfig.RoleQuery, Text: "one"}}
	keys, _ := independentKeys("scope", "space", in, nil)
	cache.data[keys[1]] = []float32{42, 1}
	ctx := context.WithValue(t.Context(), syntheticContextKey{}, "private")
	got, err := c.encode(ctx, 2, in, keys)
	require.NoError(t, err)
	require.Equal(t, [][]float32{{3, 1}, {42, 1}, {3, 1}}, got)
	require.Equal(t, 1, b.calls)
	require.Equal(t, 1, b.inputs)
	in[0].Text = "prefix one"
	changed, _ := independentKeys("scope", "space", in[:1], nil)
	_, err = c.encode(ctx, 2, in[:1], changed)
	require.NoError(t, err)
	require.Equal(t, 2, b.calls)
}

type failingIndependentBackend struct{ calls int }

func (b *failingIndependentBackend) Encode(_ context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	b.calls++
	switch b.calls {
	case 1:
		return nil, errors.New("synthetic backend failure")
	case 2:
		return [][]float32{{0, 0}}, nil
	default:
		return [][]float32{{1, 2}}, nil
	}
}
func TestIndependentProxyBackendFailureInvalidVectorsAndRetry(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &failingIndependentBackend{}
	c := &proxyCoordinator{cache: cache, backend: b, flights: map[VectorKey]*proxyFlight{}}
	in := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}}
	keys, _ := independentKeys("scope", "space", in, nil)
	_, err := c.encode(t.Context(), 2, in, keys)
	require.Error(t, err)
	_, err = c.encode(t.Context(), 2, in, keys)
	require.ErrorIs(t, err, errInvalidEmbedding)
	cache.mu.Lock()
	require.Empty(t, cache.data)
	cache.mu.Unlock()
	got, err := c.encode(t.Context(), 2, in, keys)
	require.NoError(t, err)
	require.Equal(t, [][]float32{{1, 2}}, got)
}

func TestIndependentProxyRevisionBytesStayDistinct(t *testing.T) {
	input := []embedclient.Input{{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("synthetic")}}
	a, ok := independentKeys("scope", "space", input, func(string) string { return "recipe" })
	require.True(t, ok)
	b, ok := independentKeys("scope", "space", input, func(string) string { return " recipe " })
	require.True(t, ok)
	require.NotEqual(t, a, b)
	_, ok = independentKeys("scope", "space", input, func(string) string { return "  " })
	require.False(t, ok)
}

type selectiveIndependentBackend struct{}

func (selectiveIndependentBackend) Encode(_ context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	if in[0].MediaType != "" {
		return nil, embedmodel.ErrUnsupportedContent
	}
	return [][]float32{{1, 2}}, nil
}

func TestIndependentProxyFailureIsolation(t *testing.T) {
	input := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}, {Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("invalid synthetic")}}
	keys, _ := independentKeys("scope", "space", input, func(string) string { return "r1" })
	for _, badCache := range []bool{false, true} {
		cache := &testCache{data: map[VectorKey][]float32{}}
		if badCache {
			cache.data[keys[0]] = []float32{1, 2}
			cache.data[keys[1]] = []float32{0, 0}
		}
		c := &proxyCoordinator{cache: cache, backend: selectiveIndependentBackend{}, flights: map[VectorKey]*proxyFlight{}}
		_, err := c.encode(t.Context(), 2, input, keys)
		if badCache {
			require.ErrorIs(t, err, errInvalidCache)
		} else {
			require.ErrorIs(t, err, embedmodel.ErrUnsupportedContent)
		}
		got, err := c.encode(t.Context(), 2, input[:1], keys[:1])
		require.NoError(t, err)
		require.Equal(t, [][]float32{{1, 2}}, got)
	}
}

func TestIndependentProxyCacheErrorOrigin(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}, err: fmt.Errorf("cache: %w", embedclient.ErrInvalidDimensions)}
	h, err := ProxyForIndependentInputs(selectiveIndependentBackend{}, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, nil)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(`{"model":"example","inputs":[{"role":"query","text":"synthetic"}]}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}
