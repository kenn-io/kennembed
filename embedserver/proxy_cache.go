package embedserver

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"go.kenn.io/kit/embedclient"
)

var errInvalidCache = errors.New("invalid cache response")
var errCacheLookup = errors.New("cache lookup failed")
var errRetryFlight = errors.New("retry canceled cache write")

type proxyCoordinator struct {
	mu      sync.Mutex
	cache   VectorCache
	backend embedclient.Backend
	flights map[VectorKey]*proxyFlight
}
type proxyFlight struct {
	job      *proxyJob
	done     chan struct{}
	waiters  int
	vector   []float32
	err      error
	finished bool
}
type proxyJob struct {
	ctx     context.Context
	cancel  context.CancelFunc
	keys    []VectorKey
	inputs  []embedclient.Input
	flights []*proxyFlight
}

func independentKeys(scope, space string, inputs []embedclient.Input, revision func(string) string) ([]VectorKey, bool) {
	keys := make([]VectorKey, len(inputs))
	for i, in := range inputs {
		keys[i] = VectorKey{Scope: scope, Space: space, Role: in.Role}
		if in.MediaType == "" {
			keys[i] = textVectorKey(scope, space, in)
			continue
		}
		if revision == nil {
			return nil, false
		}
		rev := revision(in.MediaType)
		if strings.TrimSpace(rev) == "" {
			return nil, false
		}
		keys[i].Space = "media/" + strconv.Quote(space) + "/" + strconv.Quote(rev) + "/" + strconv.Quote(in.MediaType)
		keys[i].SHA256 = sha256.Sum256(in.Data)
	}
	return keys, true
}

func (c *proxyCoordinator) encode(ctx context.Context, dims int, inputs []embedclient.Input, keys []VectorKey) ([][]float32, error) {
	for {
		vectors, err := c.encodeOnce(ctx, dims, inputs, keys)
		if !errors.Is(err, errRetryFlight) {
			return vectors, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}
func (c *proxyCoordinator) encodeOnce(ctx context.Context, dims int, inputs []embedclient.Input, keys []VectorKey) ([][]float32, error) {
	c.mu.Lock()
	jobCtx, cancel := context.WithCancel(context.Background())
	job := &proxyJob{ctx: jobCtx, cancel: cancel}
	unique := make(map[VectorKey]*proxyFlight)
	ordered := make([]*proxyFlight, len(keys))
	for i, key := range keys {
		f := unique[key]
		if f == nil {
			f = c.flights[key]
			if f == nil {
				f = &proxyFlight{job: job, done: make(chan struct{})}
				c.flights[key] = f
				job.keys = append(job.keys, key)
				job.inputs = append(job.inputs, inputs[i])
				job.flights = append(job.flights, f)
			}
			f.waiters++
			unique[key] = f
		}
		ordered[i] = f
	}
	c.mu.Unlock()
	if len(job.keys) > 0 {
		go c.run(job, dims)
	} else {
		cancel()
	}
	defer func() {
		c.mu.Lock()
		jobs := make(map[*proxyJob]bool)
		for _, f := range unique {
			f.waiters--
			jobs[f.job] = true
		}
		for j := range jobs {
			active := false
			for _, f := range j.flights {
				if !f.finished && f.waiters > 0 {
					active = true
					break
				}
			}
			if !active {
				j.cancel()
			}
		}
		c.mu.Unlock()
	}()
	out := make([][]float32, len(keys))
	for i, f := range ordered {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			if f.err != nil {
				return nil, f.err
			}
			out[i] = f.vector
		}
	}
	return out, nil
}
func (c *proxyCoordinator) publish(j *proxyJob, i int, v []float32, err error) {
	f := j.flights[i]
	if f.finished {
		return
	}
	f.vector, f.err, f.finished = v, err, true
	if c.flights[j.keys[i]] == f {
		delete(c.flights, j.keys[i])
	}
	close(f.done)
}
func (c *proxyCoordinator) run(j *proxyJob, dims int) {
	defer func() {
		j.cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		for i := range j.flights {
			c.publish(j, i, nil, errRetryFlight)
		}
	}()
	values, err := c.cache.Lookup(j.ctx, j.keys)
	if j.ctx.Err() != nil {
		return
	}
	if err != nil {
		err = errCacheLookup
	} else if len(values) != len(j.keys) {
		err = errInvalidCache
	}
	if err != nil {
		c.mu.Lock()
		if j.ctx.Err() != nil {
			c.mu.Unlock()
			return
		}
		for i := range j.flights {
			c.publish(j, i, nil, err)
		}
		c.mu.Unlock()
		return
	}
	var misses []int
	c.mu.Lock()
	if j.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	for i, v := range values {
		if v == nil {
			misses = append(misses, i)
			continue
		}
		if validVector(v, dims) {
			c.publish(j, i, v, nil)
		} else {
			c.publish(j, i, nil, errInvalidCache)
		}
	}
	c.mu.Unlock()
	if len(misses) == 0 || j.ctx.Err() != nil {
		return
	}
	inputs := make([]embedclient.Input, len(misses))
	for k, i := range misses {
		inputs[k] = j.inputs[i]
	}
	vectors, encodeErr := c.backend.Encode(j.ctx, dims, inputs)
	if j.ctx.Err() != nil {
		return
	}
	if encodeErr != nil || len(vectors) != len(misses) {
		if encodeErr == nil {
			encodeErr = errInvalidEmbedding
		}
		api, isAPI := errors.AsType[*embedclient.APIError](encodeErr)
		var netErr net.Error
		var urlErr *url.Error
		if len(misses) == 1 || errors.As(encodeErr, &netErr) || errors.As(encodeErr, &urlErr) || (isAPI && (api.CredentialsRejected() || api.Retryable() || api.StatusCode == http.StatusTooManyRequests || api.StatusCode >= 500)) {
			c.mu.Lock()
			if j.ctx.Err() != nil {
				c.mu.Unlock()
				return
			}
			for _, i := range misses {
				c.publish(j, i, nil, encodeErr)
			}
			c.mu.Unlock()
			return
		}
		retry := func(i int) {
			if j.ctx.Err() != nil {
				return
			}
			c.mu.Lock()
			needed := j.flights[i].waiters > 0
			c.mu.Unlock()
			if !needed {
				return
			}
			result, e := c.backend.Encode(j.ctx, dims, []embedclient.Input{j.inputs[i]})
			if j.ctx.Err() != nil {
				return
			}
			if e == nil && (len(result) != 1 || !validVector(result[0], dims)) {
				e = errInvalidEmbedding
			}
			if e != nil {
				c.mu.Lock()
				if j.ctx.Err() != nil {
					c.mu.Unlock()
					return
				}
				c.publish(j, i, nil, e)
				c.mu.Unlock()
				return
			}
			c.storeAndPublish(j, []int{i}, result)
		}
		// Limit both goroutines and simultaneous retries for large admitted batches.
		work := make(chan int)
		var wg sync.WaitGroup
		for range min(8, len(misses)) {
			wg.Go(func() {
				for i := range work {
					retry(i)
				}
			})
		}
		for _, i := range misses {
			select {
			case work <- i:
			case <-j.ctx.Done():
				break
			}
			if j.ctx.Err() != nil {
				break
			}
		}
		close(work)
		wg.Wait()
		return
	}
	var good []int
	var goodVectors [][]float32
	c.mu.Lock()
	if j.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	for k, i := range misses {
		if !validVector(vectors[k], dims) {
			c.publish(j, i, nil, errInvalidEmbedding)
		} else {
			good = append(good, i)
			goodVectors = append(goodVectors, vectors[k])
		}
	}
	c.mu.Unlock()
	c.storeAndPublish(j, good, goodVectors)
}

func (c *proxyCoordinator) storeAndPublish(j *proxyJob, indices []int, vectors [][]float32) {
	if len(indices) == 0 || j.ctx.Err() != nil {
		return
	}
	keys := make([]VectorKey, len(indices))
	for k, i := range indices {
		keys[k] = j.keys[i]
	}
	c.cache.Store(j.ctx, keys, vectors)
	if j.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if j.ctx.Err() != nil {
		return
	}
	for k, i := range indices {
		c.publish(j, i, vectors[k], nil)
	}
}
