package embedserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"go.kenn.io/kit/embedclient"
	"go.kenn.io/kit/embedconfig"
	"go.kenn.io/kit/embedmodel"
)

// RequestLimiter decides whether a principal may make another request.
// The application retains the same limiter across requests for that principal.
type RequestLimiter interface{ Allow() bool }

// Principal carries the application's per-request limits.
// Zero caps and a nil Requests impose no limit beyond the body ceiling.
type Principal struct {
	CacheScope string
	MaxInputs  int
	MaxBytes   int64
	// Requests charges both /lookup and /embed on a cached gateway, so a cold fill costs two requests per batch and a warm fill costs one.
	Requests RequestLimiter
}

// VectorKey identifies text by principal scope, vector identity, role, and
// SHA-256 of the exact text sent to the gateway, including affixes.
type VectorKey struct {
	Scope, Space string
	Role         embedconfig.Role
	SHA256       [32]byte
}

// VectorCache stores validated vectors. Lookup returns one entry per key, with nil for a miss.
// A vector with the wrong dimension, non-finite values, or all zero values fails the entire lookup with 500 internal_error.
// Implementations must be safe for concurrent use. Store reports failures through
// the application's own logging; while Store keeps failing, later lookups miss and the provider is called again until a write succeeds.
// Proxy stores inline with the request context. ProxyForIndependentInputs shares
// work and requires Store to complete synchronously and honor cancellation.
type VectorCache interface {
	Lookup(context.Context, []VectorKey) ([][]float32, error)
	Store(context.Context, []VectorKey, [][]float32)
}

// ProxyOptions configures authentication and the model and role policy.
type ProxyOptions struct {
	Cache          VectorCache
	Descriptor     embedmodel.Descriptor
	Authorize      func(*http.Request) (Principal, error)
	AllowDocuments bool
}

// Proxy serves the embedding contract on the application's listener. The
// backend must match Descriptor. Build both from the same configuration; kit
// does not check that they match. The application owns authentication and TLS.
// Route and method errors precede authorization. Thereafter checks run in order:
// authorization, principal limits, body size and request shape, model,
// dimensions, input validity, allowed roles, input count, and request limit.
// The request limit charges admitted /embed and /lookup requests.
// Applications serving /lookup should set MaxInputs to limit the number of vectors returned per request.
// Every Authorize error produces 401 unauthorized with a fixed message and no WWW-Authenticate header.
// An Authorize hook that reads the body must cap it and restore r.Body for the gateway.
// Negative MaxInputs or MaxBytes, or a blank CacheScope when Cache is set, produces 500 internal_error.
func Proxy(backend embedclient.Backend, opts ProxyOptions) (http.Handler, error) {
	return proxy(backend, opts, false, nil)
}

// ProxyForIndependentInputs enables scoped reuse for independent inputs. The
// caller certifies that results and errors depend only on each input and key,
// even when inputs are regrouped. Reuse must be authorized within each scope;
// credentials must be service-owned, operations bounded and cancellation-aware,
// and cache writes synchronous. mediaRevision identifies the complete media
// preprocessing recipe; a blank revision disables sharing for that batch.
func ProxyForIndependentInputs(backend embedclient.Backend, opts ProxyOptions, mediaRevision func(string) string) (http.Handler, error) {
	if opts.Cache == nil {
		return nil, errors.New("embed proxy: independent inputs require a cache")
	}
	return proxy(backend, opts, true, mediaRevision)
}

type independentProxyHandler struct {
	http.Handler
	coordinator *proxyCoordinator
}

func proxy(backend embedclient.Backend, opts ProxyOptions, independent bool, mediaRevision func(string) string) (http.Handler, error) {
	if backend == nil {
		return nil, errors.New("embed proxy: nil backend")
	}
	if opts.Authorize == nil {
		return nil, errors.New("embed proxy: nil authorize hook")
	}
	if err := opts.Descriptor.Validate(); err != nil {
		return nil, err
	}
	var space string
	if opts.Cache != nil {
		var err error
		space, err = opts.Descriptor.VectorIdentity()
		if err != nil {
			return nil, err
		}
	}
	model := strings.TrimSpace(opts.Descriptor.Model.Name)
	dimensions := opts.Descriptor.Model.Dimensions
	var coordinator *proxyCoordinator
	if independent {
		coordinator = &proxyCoordinator{cache: opts.Cache, backend: backend, flights: make(map[VectorKey]*proxyFlight)}
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !checkKitRoute(w, r, opts.Cache != nil) {
			return
		}
		principal, err := opts.Authorize(r)
		if err != nil {
			writeError(w, 401, "unauthorized", "unauthorized")
			return
		}
		if opts.Cache != nil && strings.TrimSpace(principal.CacheScope) == "" {
			writeError(w, 500, "internal_error", "missing cache scope")
			return
		}
		if principal.MaxInputs < 0 || principal.MaxBytes < 0 {
			writeError(w, 500, "internal_error", "invalid principal limits")
			return
		}
		maxBody := int64(maxRequestBody)
		if principal.MaxBytes > 0 && principal.MaxBytes < maxBody {
			maxBody = principal.MaxBytes
		}
		policy := proxyAdmitPolicy{
			model:          model,
			dimensions:     dimensions,
			space:          space,
			allowDocuments: opts.AllowDocuments,
			maxInputs:      principal.MaxInputs,
			requests:       principal.Requests,
		}
		if strings.HasSuffix(r.URL.Path, "/lookup") {
			serveLookup(w, r, maxBody, principal.CacheScope, space, opts.Cache, policy)
			return
		}
		var store func([]embedclient.Input, [][]float32)
		if opts.Cache != nil {
			store = func(inputs []embedclient.Input, vectors [][]float32) {
				var keys []VectorKey
				var values [][]float32
				for i, in := range inputs {
					if in.MediaType == "" {
						keys = append(keys, textVectorKey(principal.CacheScope, space, in))
						values = append(values, vectors[i])
					}
				}
				if len(keys) > 0 {
					opts.Cache.Store(r.Context(), keys, values)
				}
			}
		}
		encode := func(ctx context.Context, dims int, inputs []embedclient.Input) ([][]float32, error) {
			if coordinator != nil {
				if keys, ok := independentKeys(principal.CacheScope, space, inputs, mediaRevision); ok {
					return coordinator.encode(ctx, dims, inputs, keys)
				}
			}
			vectors, err := validatedEncode(ctx, backend.Encode, dims, inputs)
			if err == nil && store != nil {
				store(inputs, vectors)
			}
			return vectors, err
		}
		serveKitProxy(w, r, backend, maxBody, policy, encode)
	})
	if coordinator != nil {
		return &independentProxyHandler{handler, coordinator}, nil
	}
	return handler, nil
}

func textVectorKey(scope, space string, in embedclient.Input) VectorKey {
	return VectorKey{scope, space, in.Role, embedclient.HashText(in.Text)}
}
