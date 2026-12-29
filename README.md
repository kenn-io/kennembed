# Kennembed

Run local text, image and face embeddings over a loopback HTTP API. Text runs
on llama.cpp with Metal, Vulkan, CUDA or CPU. ONNX Runtime handles images and
faces. Installed models work offline.

Use `--resolve-model Qwen/Qwen3-VL-2B-Instruct-GGUF:Q8_0` to download the image reader, then send images to `/v1/chat/completions` for descriptions and visible text. Send one inline JPEG or PNG up to 20 MiB, 4,194,304 pixels, and 4,096 pixels per side. The reader shrinks large images and may miss small print.

Chat responses default to 1,024 output tokens. Set `max_completion_tokens` for longer results and check `finish_reason` for `length`, which indicates truncation.

Use `kennembed --resolve-model ggml-org/GLM-OCR-GGUF:Q8_0` to download GLM-OCR ahead of time. GLM-OCR reads screenshot text with the prompt `Text Recognition:`. It accepts JPEG and PNG images up to 20 MiB and 8,192 pixels per side. It shrinks large screenshots and may miss small text. Its first download is about 1.4 GB, and alternating it with embeddings reloads models under the default limit.

By default, one text model, image reader, or text/image pair stays loaded at a time. While a photo is being read, embedding requests get a 429 "busy" response, and alternating the two reloads a model each time. Use `--max-resident-models 2` to keep an embedding model and the image reader loaded together; this uses about 2.3 GB more memory.

Kennembed was extracted from [Kit](https://github.com/kenn-io/kit/tree/500523f70281e9728953af921b9f71517464a689/kennembed).
It shares the protocol 2 runtime directory, configuration and model caches.
Kit still provides the Go client, installer and discovery packages. Direct
server users import `github.com/kenn-io/kennembed/embedserver`.

See the [installation guide](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md),
[HTTP contract](openapi.json) and [model comparison](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

To use one server from several computers, see
[Share one server with other computers](docs/how-to/share-server.md).

## Build from source

Use the Go version in go.mod, Python 3, a C++ compiler, and Docker (with amd64 emulation on arm64 hosts) when staging Linux arm64. Stage the verified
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

## Contributing

We welcome bug reports and feature requests from everyone. To protect our users'
security, we accept pull requests only from trusted collaborators, so please do
not send unsolicited ones. See [CONTRIBUTING.md](CONTRIBUTING.md) for how to
report a problem, request a feature, or become a collaborator.
