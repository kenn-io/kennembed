package embedserver

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"go.kenn.io/kit/embedmodel"
)

type gatedIndependentBackend struct {
	mu       sync.Mutex
	calls    int
	seen     []embedclient.Input
	started  chan struct{}
	release  chan struct{}
	canceled chan struct{}
	distinct bool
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
			if b.canceled != nil {
				close(b.canceled)
			}
			return nil, ctx.Err()
		}
	}
	out := make([][]float32, len(inputs))
	for i := range out {
		out[i] = []float32{1, 2}
		if b.distinct && inputs[i].MediaType != "" {
			out[i] = []float32{3, 4}
		}
	}
	return out, nil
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
	media := embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("sample")}
	keys, _ := independentKeys("scope", "space", []embedclient.Input{media}, func(string) string { return "r1" })
	b := &gatedIndependentBackend{started: make(chan struct{}, 1), release: make(chan struct{}), canceled: make(chan struct{})}
	c := &proxyCoordinator{cache: &testCache{data: map[VectorKey][]float32{}}, backend: b, flights: map[VectorKey]*proxyFlight{}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := c.encode(ctx, 2, []embedclient.Input{media}, keys); done <- err }()
	<-b.started
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	<-b.canceled
	close(b.release)
	_, err := c.encode(t.Context(), 2, []embedclient.Input{media}, keys)
	require.NoError(t, err)
	require.Equal(t, 2, b.calls)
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
	synctest.Test(t, func(t *testing.T) {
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
		synctest.Wait()
		close(cache.release)
		require.NoError(t, <-second)
		b.mu.Lock()
		defer b.mu.Unlock()
		require.Equal(t, 1, b.calls)

	})
}
func TestIndependentProxyUncertifiedMixedBatchWarmsTextLookup(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}}
	b := &gatedIndependentBackend{distinct: true}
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
func TestIndependentProxyInitiatorCancellationDoesNotCancelWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		close(b.release)
		require.NoError(t, <-second)
		b.mu.Lock()
		defer b.mu.Unlock()
		require.Equal(t, 1, b.calls)

	})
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

}

type failingIndependentBackend struct{ calls int }

func (b *failingIndependentBackend) Encode(_ context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	b.calls++
	switch b.calls {
	case 1:
		return nil, errors.New("synthetic backend failure")
	case 2:
		return [][]float32{{0, 0}}, nil
	case 3:
		return nil, nil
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
	text := embedclient.Input{Role: embedconfig.RoleQuery, Text: "sample"}
	media := embedclient.Input{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("sample")}
	keys, ok := independentKeys("scope", "space", []embedclient.Input{text, media}, func(string) string { return "r1" })
	require.True(t, ok)
	require.NotEqual(t, keys[0], keys[1])
	for _, key := range keys {
		require.Equal(t, "af2bdbe1aa9b6ec1e2ade1d694f41fc71a831d0268e9891562113d8a62add1bf", hex.EncodeToString(key.SHA256[:]))
	}
	_, ok = independentKeys("scope", "space", []embedclient.Input{text, media}, nil)
	require.False(t, ok)

}

type selectiveIndependentBackend struct{}

func (selectiveIndependentBackend) Encode(_ context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	out := make([][]float32, len(in))
	for i, input := range in {
		if input.MediaType != "" {
			return nil, embedmodel.ErrUnsupportedContent
		}
		out[i] = []float32{1, 2}
	}
	return out, nil
}

func TestIndependentProxyCacheErrorOrigin(t *testing.T) {
	cache := &testCache{data: map[VectorKey][]float32{}, err: fmt.Errorf("cache: %w", embedclient.ErrInvalidDimensions)}
	h, err := ProxyForIndependentInputs(selectiveIndependentBackend{}, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, nil)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(`{"model":"example","inputs":[{"role":"query","text":"synthetic"}]}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

type gatedLookupCache struct {
	*testCache
	started chan struct{}
	release chan struct{}
}

func (c *gatedLookupCache) Lookup(ctx context.Context, keys []VectorKey) ([][]float32, error) {
	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-c.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.testCache.Lookup(ctx, keys)
}

type isolationBackend struct {
	mu        sync.Mutex
	calls     [][]embedclient.Input
	malformed bool
}

func (b *isolationBackend) Encode(_ context.Context, _ int, in []embedclient.Input) ([][]float32, error) {
	b.mu.Lock()
	b.calls = append(b.calls, append([]embedclient.Input(nil), in...))
	b.mu.Unlock()
	if !b.malformed {
		for _, x := range in {
			if x.MediaType != "" {
				return nil, embedmodel.ErrUnsupportedContent
			}
		}
	}
	out := make([][]float32, len(in))
	for i, x := range in {
		out[i] = []float32{1, 2}
		if b.malformed && x.MediaType != "" {
			out[i] = []float32{0, 0}
		}
	}
	return out, nil
}
func TestIndependentProxyJoinedFailureIsolationAndCancellation(t *testing.T) {
	inputs := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "synthetic"}, {Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte("corrupt")}}
	keys, _ := independentKeys("scope", "space", inputs, func(string) string { return "r1" })
	for _, mode := range []string{"unsupported", "cache", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backing := &testCache{data: map[VectorKey][]float32{}}
				if mode == "cache" {
					backing.data[keys[0]] = []float32{9, 8}
					backing.data[keys[1]] = []float32{0, 0}
				}
				cache := &gatedLookupCache{testCache: backing, started: make(chan struct{}, 1), release: make(chan struct{})}
				backend := &isolationBackend{malformed: mode == "malformed"}
				c := &proxyCoordinator{cache: cache, backend: backend, flights: map[VectorKey]*proxyFlight{}}
				batch, canceled := make(chan error, 1), make(chan error, 1)
				type result struct {
					v   [][]float32
					err error
				}
				single := make(chan result, 1)
				go func() { _, err := c.encode(t.Context(), 2, inputs, keys); batch <- err }()
				<-cache.started
				go func() { v, err := c.encode(t.Context(), 2, inputs[:1], keys[:1]); single <- result{v, err} }()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() { _, err := c.encode(ctx, 2, inputs[:1], keys[:1]); canceled <- err }()
				synctest.Wait()
				cancel()
				require.ErrorIs(t, <-canceled, context.Canceled)
				close(cache.release)
				got := <-single
				require.NoError(t, got.err)
				want := [][]float32{{1, 2}}
				if mode == "cache" {
					want = [][]float32{{9, 8}}
				}
				require.Equal(t, want, got.v)
				err := <-batch
				switch mode {
				case "cache":
					require.ErrorIs(t, err, errInvalidCache)
				case "unsupported":
					require.ErrorIs(t, err, embedmodel.ErrUnsupportedContent)
				case "malformed":
					require.ErrorIs(t, err, errInvalidEmbedding)
				}
				synctest.Wait()
				require.Equal(t, 1, backing.calls)
				backend.mu.Lock()
				defer backend.mu.Unlock()
				switch mode {
				case "cache":
					require.Empty(t, backend.calls)
				case "unsupported":
					require.Len(t, backend.calls, 3)
					require.Len(t, backend.calls[0], 2)
					require.Len(t, backend.calls[1], 1)
					require.Len(t, backend.calls[2], 1)
					require.ElementsMatch(t, inputs, []embedclient.Input{backend.calls[1][0], backend.calls[2][0]})
				case "malformed":
					require.Len(t, backend.calls, 1)
					require.Len(t, backend.calls[0], 2)
				}
			})
		})
	}
}

type orderedMediaBackend struct {
	mu      sync.Mutex
	counts  map[byte]int
	texts   []string
	started chan struct{}
	release chan struct{}
	value   float32
}

func (b *orderedMediaBackend) Encode(ctx context.Context, _ int, inputs []embedclient.Input) ([][]float32, error) {
	out := make([][]float32, len(inputs))
	for i, in := range inputs {
		if in.MediaType == "" {
			b.mu.Lock()
			b.texts = append(b.texts, in.Text)
			b.mu.Unlock()
		} else {
			b.mu.Lock()
			b.counts[in.Data[0]]++
			b.mu.Unlock()
		}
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
		v := float32(len(in.Text))
		if in.MediaType != "" {
			v = float32(in.Data[0])
		}
		if b.value != 0 {
			v = b.value
		}
		out[i] = []float32{v, 1}
	}
	return out, nil
}
func mediaBody(bytes ...byte) string {
	inputs := make([]map[string]string, len(bytes))
	for i, v := range bytes {
		inputs[i] = map[string]string{"role": "query", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString([]byte{v})}
	}
	body, _ := json.Marshal(map[string]any{"model": "example", "inputs": inputs})
	return string(body)
}
func proxyMediaRequest(ctx context.Context, h http.Handler, token string, bytes ...byte) (int, [][]float32, error) {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/embed", strings.NewReader(mediaBody(bytes...)))
	req.Header.Set("Authorization", token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var response struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK {
		return w.Code, nil, fmt.Errorf("status %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		return w.Code, nil, err
	}
	vectors := make([][]float32, len(response.Data))
	for i, item := range response.Data {
		vectors[i] = item.Embedding
	}
	return w.Code, vectors, nil
}
func TestIndependentProxySixClientsMixedOrderedOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &testCache{data: map[VectorKey][]float32{}}
		backend := &orderedMediaBackend{counts: map[byte]int{}, started: make(chan struct{}, 1), release: make(chan struct{})}
		var release sync.Once
		t.Cleanup(func() { release.Do(func() { close(backend.release) }) })
		limiters := make([]*atomicLimiter, 6)
		for i := range limiters {
			limiters[i] = &atomicLimiter{}
		}
		h, err := ProxyForIndependentInputs(backend, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(r *http.Request) (Principal, error) {
			for i, l := range limiters {
				if r.Header.Get("Authorization") == fmt.Sprint(i) {
					return Principal{CacheScope: "scope", Requests: l}, nil
				}
			}
			return Principal{}, errors.New("bad token")
		}}, func(string) string { return "r1" })
		require.NoError(t, err)
		results := make(chan error, 20)
		for i := range 20 {
			go func(i int) {
				order := []byte{11, 22, 11}
				if i%2 != 0 {
					order = []byte{22, 11, 22}
				}
				_, vectors, e := proxyMediaRequest(t.Context(), h, fmt.Sprint(i%6), order...)
				if e == nil {
					for j, v := range vectors {
						if len(v) != 2 || v[0] != float32(order[j]) || v[1] != 1 {
							e = fmt.Errorf("order %v got %v", order, vectors)
							break
						}
					}
					if len(vectors) != len(order) {
						e = fmt.Errorf("wrong count %v", vectors)
					}
				}
				results <- e
			}(i)
		}
		synctest.Wait()
		release.Do(func() { close(backend.release) })
		for range 20 {
			require.NoError(t, <-results)
		}
		for i, l := range limiters {
			l.mu.Lock()
			got := l.count
			l.mu.Unlock()
			expected := 3
			if i < 2 {
				expected = 4
			}
			require.Equal(t, expected, got)
		}
		_, vectors, err := proxyMediaRequest(t.Context(), h, "0", 22, 11)
		require.NoError(t, err)
		require.Equal(t, [][]float32{{22, 1}, {11, 1}}, vectors)
		backend.mu.Lock()
		require.Equal(t, map[byte]int{11: 1, 22: 1}, backend.counts)
		backend.mu.Unlock()
		body := `{"model":"example","inputs":[{"role":"query","text":"# Synthetic Markdown\ntext"}]}`
		request := func(token, body string) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body))
			req.Header.Set("Authorization", token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			require.Equal(t, 200, w.Code, w.Body.String())
		}
		backend.release = make(chan struct{})
		statuses := make(chan int, 6)
		for i := range 6 {
			go func(i int) {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/embed", strings.NewReader(body))
				req.Header.Set("Authorization", fmt.Sprint(i))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				statuses <- w.Code
			}(i)
		}
		synctest.Wait()
		close(backend.release)
		for range 6 {
			require.Equal(t, http.StatusOK, <-statuses)
		}
		for i, l := range limiters {
			l.mu.Lock()
			got := l.count
			l.mu.Unlock()
			expected := 4
			if i < 2 {
				expected = 5
			}
			if i == 0 {
				expected++
			}
			require.Equal(t, expected, got)
		}
		backend.mu.Lock()
		require.Equal(t, []string{"# Synthetic Markdown\ntext"}, backend.texts)
		backend.mu.Unlock()
		request("0", strings.Replace(body, "# Synthetic", "prefix: # Synthetic", 1))
		backend.mu.Lock()
		defer backend.mu.Unlock()
		require.Equal(t, []string{"# Synthetic Markdown\ntext", "prefix: # Synthetic Markdown\ntext"}, backend.texts)
	})
}

func TestIndependentProxyWarmHitDoesNotWaitForColdBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &testCache{data: map[VectorKey][]float32{}}
		backend := &orderedMediaBackend{counts: map[byte]int{}, started: make(chan struct{}, 1), release: make(chan struct{})}
		h, err := ProxyForIndependentInputs(backend, ProxyOptions{Descriptor: proxyDescriptor(), Cache: cache, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, func(string) string { return "r1" })
		require.NoError(t, err)
		space, err := proxyDescriptor().VectorIdentity()
		require.NoError(t, err)
		keys, _ := independentKeys("scope", space, []embedclient.Input{{Role: embedconfig.RoleQuery, MediaType: "image/png", Data: []byte{22}}}, func(string) string { return "r1" })
		cache.data[keys[0]] = []float32{22, 1}
		done := make(chan error, 1)
		go func() { _, _, e := proxyMediaRequest(t.Context(), h, "", 11, 22); done <- e }()
		<-backend.started
		warm := make(chan error, 1)
		go func() {
			_, v, e := proxyMediaRequest(t.Context(), h, "", 22)
			if e == nil && (len(v) != 1 || v[0][0] != 22) {
				e = fmt.Errorf("bad warm result: %v", v)
			}
			warm <- e
		}()
		synctest.Wait()
		select {
		case e := <-warm:
			require.NoError(t, e)
		default:
			t.Error("warm request blocked behind cold inference")
		}
		close(backend.release)
		require.NoError(t, <-done)
	})
}

type batchRegressionBackend struct {
	mu    sync.Mutex
	calls [][]byte
	mode  string
}

func (b *batchRegressionBackend) Encode(_ context.Context, _ int, inputs []embedclient.Input) ([][]float32, error) {
	var call []byte
	for _, input := range inputs {
		call = append(call, input.Data[0])
	}
	b.mu.Lock()
	b.calls = append(b.calls, call)
	b.mu.Unlock()
	if b.mode == "short" && len(inputs) > 1 {
		return [][]float32{{1, 1}}, nil
	}
	if b.mode == "transport" {
		return nil, fmt.Errorf("wrapped: %w", &embedclient.TransportError{Err: io.ErrUnexpectedEOF})
	}
	if b.mode == "dimensions" {
		return nil, fmt.Errorf("wrapped: %w", embedclient.ErrInvalidDimensions)
	}
	if b.mode == "endpoint" {
		return nil, &embedclient.APIError{StatusCode: http.StatusNotFound}
	}
	if b.mode == "throttle" {
		return nil, &embedclient.APIError{StatusCode: http.StatusTooManyRequests}
	}
	out := make([][]float32, len(inputs))
	for i, input := range inputs {
		out[i] = []float32{float32(input.Data[0]), 1}
	}
	return out, nil
}
func TestIndependentProxyBatchedMissesAndAmbiguousRetry(t *testing.T) {
	for _, mode := range []string{"success", "short", "throttle"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backend := &batchRegressionBackend{mode: mode}
				h, err := ProxyForIndependentInputs(backend, ProxyOptions{Descriptor: proxyDescriptor(), Cache: &testCache{data: map[VectorKey][]float32{}}, Authorize: func(*http.Request) (Principal, error) { return Principal{CacheScope: "scope"}, nil }}, func(string) string { return "r1" })
				require.NoError(t, err)
				input := []byte{1, 2}
				if mode == "success" {
					input = []byte{1, 2, 3, 4, 5, 6, 7, 8}
				}
				status, vectors, err := proxyMediaRequest(t.Context(), h, "", input...)
				if mode == "throttle" {
					require.Error(t, err)
					if mode == "throttle" {
						require.Equal(t, http.StatusTooManyRequests, status)
					}
					synctest.Wait()
					backend.mu.Lock()
					count := len(backend.calls)
					backend.mu.Unlock()
					require.Equal(t, 1, count)
					return
				}
				require.NoError(t, err)
				require.Len(t, vectors, len(input))
				for i, v := range vectors {
					require.Equal(t, float32(i+1), v[0])
				}
				require.Len(t, backend.calls[0], len(input))
				if mode == "short" {
					require.Len(t, backend.calls, 3)
				} else {
					require.Len(t, backend.calls, 1)
				}
			})
		})
	}
}

func TestIndependentProxyJoinedSharedFailures(t *testing.T) {
	failures := []error{&url.Error{Op: "Post", URL: "synthetic", Err: errors.New("transport")}, &embedclient.TransportError{Err: io.ErrUnexpectedEOF}, embedclient.ErrInvalidDimensions, &embedclient.APIError{StatusCode: http.StatusNotFound}, &embedclient.APIError{StatusCode: http.StatusUnauthorized}, &embedclient.APIError{StatusCode: http.StatusServiceUnavailable}, &embedclient.APIError{StatusCode: http.StatusTooManyRequests}}
	for _, failure := range failures {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				backend := &outageReviewBackend{started: make(chan struct{}), release: make(chan struct{}), failure: failure}
				backing := &testCache{data: map[VectorKey][]float32{}}
				c := &proxyCoordinator{cache: backing, backend: backend, flights: map[VectorKey]*proxyFlight{}}
				inputs := []embedclient.Input{{Role: embedconfig.RoleQuery, Text: "one"}, {Role: embedconfig.RoleQuery, Text: "two"}}
				keys, _ := independentKeys("scope", "space", inputs, nil)
				done := make(chan error, 3)
				go func() { _, err := c.encode(t.Context(), 2, inputs, keys); done <- err }()
				<-backend.started
				for i := range inputs {
					go func(i int) { _, err := c.encode(t.Context(), 2, inputs[i:i+1], keys[i:i+1]); done <- err }(i)
				}
				synctest.Wait()
				close(backend.release)
				for range 3 {
					require.ErrorIs(t, <-done, failure)
				}
				synctest.Wait()
				backend.mu.Lock()
				require.Equal(t, 1, backend.calls)
				backend.mu.Unlock()
				require.Equal(t, 1, backing.calls)
				require.Empty(t, backing.data)
			})
		})
	}
}
