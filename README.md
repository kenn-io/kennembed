# Kennembed

Run local text, image and face embeddings over a loopback HTTP API. Text runs
on llama.cpp with Metal, Vulkan, CUDA or CPU. ONNX Runtime handles images and
faces. Installed models work offline.

Kennembed was extracted from [Kit](https://github.com/kenn-io/kit/tree/500523f70281e9728953af921b9f71517464a689/kennembed).
It shares the protocol 2 runtime directory, configuration and model caches.
Kit still provides the Go client, installer and discovery packages. Direct
server users import `github.com/kenn-io/kennembed/embedserver`.

See the [installation guide](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md),
[HTTP contract](openapi.json) and [model comparison](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

## Share cached vectors between two Kit clients

Run [TestProxyLookupFill](embedserver/lookup_test.go) with a synthetic backend
and two independent in-memory stores. It uses Nemotron 3.5 Embed 8B metadata
without downloading weights.

```sh
GOWORK=off go test ./embedserver -run '^TestProxyLookupFill$' -count=1 -v
```

The standalone command stays on loopback. To host the gateway, mount
`embedserver.Proxy` on your application's TLS listener, supply a backend
matching the pinned descriptor and provide a concurrency-safe `VectorCache`.
Enable `AllowDocuments` for indexing. Authenticate each request in `Authorize`
and assign a nonempty `Principal.CacheScope` shared only by devices allowed
to reuse each other's vectors.

Each client keeps its own index. Set the deployment API to `embedconfig.APIKit`,
use the gateway's HTTPS base URL and pass a device token in `APIKey`.
Call `LookupEncodeFunc` with the document role and the descriptor's
`VectorIdentity`, then use that encoder with `vector.Fill`. Include the
document prefix exactly once in the prepared text.

After the first fill completes, the second client sends only metadata and
SHA-256 digests for matching inputs. It sends text for misses. A lookup
error stops the fill.

## Build from source

Use the Go version in go.mod, Python 3 and a C++ compiler. Stage the verified
runtime libraries and build the executable into the same directory.

```sh
python3 .github/scripts/stage-onnx.py --output .local/bundle
go build -o .local/bundle/kennembed ./cmd/kennembed
.local/bundle/kennembed
```

Run `go test ./...` for the portable tests. For native parity, set
`KIT_EMBED_TEST_DIR` to a fixture directory, run
`go run .github/scripts/stage-embed-test.go` and set `KIT_EMBED_TEST_LIBRARY`
to the library path printed by the staging script.

Release tags use `vX.Y.Z`. The workflow packages five platform archives,
checks native inference and publishes checksums and installer pins for Kit.
