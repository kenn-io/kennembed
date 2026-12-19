# Kennembed

Run local text, image and face embeddings over a loopback HTTP API. Text runs
on llama.cpp with Metal, Vulkan, CUDA or CPU. ONNX Runtime handles images and
faces. Installed models work offline.

**[Install Kennembed and run your first search](docs/get-started/first-search.md)**
with a prebuilt bundle and a small English model. The tutorial checks the
server, embeds three sentences and shows how to rank the results.

[Documentation](docs/index.md) · [Run offline](docs/how-to/operate.md) ·
[CLI and HTTP reference](docs/reference/server.md) ·
[Agent setup checklist](docs/how-to/agent-setup.md)

## Using Kennembed with Kit

Kennembed was extracted from [Kit](https://github.com/kenn-io/kit/tree/500523f70281e9728953af921b9f71517464a689/kennembed).
It shares the protocol 2 runtime directory, configuration and model caches.
Kit still provides the Go client, installer and discovery packages. Direct
server users import `github.com/kenn-io/kennembed/embedserver`.

See the [Kit installer guide](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md),
[HTTP contract](openapi.json) and [model comparison](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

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
