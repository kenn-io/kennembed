package embedserver

import (
	"context"
	"crypto/sha256"
	"errors"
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
	ctx      context.Context
	cancel   context.CancelFunc
	keys     []VectorKey
	inputs   []embedclient.Input
	flights  []*proxyFlight
	writing  bool
	detached bool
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
			if !active && !j.detached {
				j.detached = true
				j.cancel()
				if !j.writing {
					for i, f := range j.flights {
						if !f.finished && c.flights[j.keys[i]] == f {
							delete(c.flights, j.keys[i])
						}
					}
				}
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
	defer j.cancel()
	values, err := c.cache.Lookup(j.ctx, j.keys)
	if err != nil {
		err = errCacheLookup
	} else if len(values) != len(j.keys) {
		err = errInvalidCache
	}
	if err != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if j.detached {
			err = errRetryFlight
		}
		for i := range j.flights {
			c.publish(j, i, nil, err)
		}
		return
	}
	for i, v := range values {
		c.mu.Lock()
		if j.detached {
			for k := range j.flights {
				c.publish(j, k, nil, errRetryFlight)
			}
			c.mu.Unlock()
			return
		}
		if v != nil {
			if validVector(v, dims) {
				c.publish(j, i, v, nil)
			} else {
				c.publish(j, i, nil, errInvalidCache)
			}
			c.mu.Unlock()
			continue
		}
		c.mu.Unlock()
		result, encodeErr := validatedEncode(j.ctx, c.backend.Encode, dims, []embedclient.Input{j.inputs[i]})
		if encodeErr == nil {
			c.mu.Lock()
			if j.detached {
				encodeErr = errRetryFlight
			} else {
				j.writing = true
			}
			c.mu.Unlock()
			if encodeErr == nil {
				c.cache.Store(j.ctx, []VectorKey{j.keys[i]}, result)
			}
		}
		c.mu.Lock()
		j.writing = false
		if j.detached {
			encodeErr = errRetryFlight
		}
		if encodeErr != nil {
			c.publish(j, i, nil, encodeErr)
		} else {
			c.publish(j, i, result[0], nil)
		}
		c.mu.Unlock()
	}
}
