# Kennembed

Run local text, image and face embeddings over a loopback HTTP API. Text runs
on llama.cpp with Metal, Vulkan, CUDA or CPU. ONNX Runtime handles images and
faces. Installed models work offline.

Use `--resolve-model Qwen/Qwen3-VL-2B-Instruct-GGUF:Q8_0` to download the image reader, then send images to `/v1/chat/completions` for descriptions and visible text. Send one inline JPEG or PNG up to 20 MiB, 4,194,304 pixels, and 4,096 pixels per side. The reader shrinks large images and may miss small print.

Chat responses default to 1,024 output tokens. Set `max_completion_tokens` for longer results and check `finish_reason` for `length`, which indicates truncation. PP-OCRv6 tiny always returns `stop` with zero token counts. It requires a text part without NUL characters and a positive `max_completion_tokens` if supplied, but neither value changes the text it returns.

For screenshot text on the CPU, set `model` to `PaddlePaddle/PP-OCRv6_tiny`. It reads level text only. It runs on the CPU even when a GPU is available and accepts JPEG and PNG images up to 20 MiB and 8,192 pixels per side. Run `kennembed --resolve-model PaddlePaddle/PP-OCRv6_tiny` to download both files (6.2 MB) ahead of time.

Use `kennembed --resolve-model ggml-org/GLM-OCR-GGUF:Q8_0` to download GLM-OCR ahead of time. GLM-OCR reads screenshot text with the prompt `Text Recognition:`. It accepts JPEG and PNG images up to 20 MiB and 8,192 pixels per side. It shrinks large screenshots and may miss small text. Its first download is about 1.4 GB, and alternating it with embeddings reloads models under the default limit.

By default, one text model, image reader, or text/image pair stays loaded at a time. While a photo is being read, embedding requests get a 429 "busy" response, and alternating the two reloads a model each time. Use `--max-resident-models 2` to keep an embedding model and the image reader loaded together; this uses about 2.3 GB more memory.

Kennembed was extracted from [Kit](https://github.com/kenn-io/kit/tree/500523f70281e9728953af921b9f71517464a689/kennembed).
It shares the protocol 2 runtime directory, configuration and model caches.
Kit still provides the Go client, installer and discovery packages. Direct
server users import `go.kenn.io/kennembed/embedserver`.

See the [installation guide](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md),
[HTTP contract](openapi.json) and [model comparison](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

To use one server from several computers, see
[Share one server with other computers](docs/how-to/share-server.md).

## Compare models locally

Run `kennembed web` and open the loopback URL it prints. If Kennembed is already
running in the same data directory, the command connects to it. Otherwise it
runs in the foreground. A bare `kennembed` or `kennembed serve` still starts
the server. Use the same `--data-dir` on all commands if you set one.
The dashboard and comparison commands are local only. Servers configured
with an API key expose inference and discovery, keeping local samples private.

- **Choose a model** starts with the app you use. Change the priority to
  sort by search quality, indexing time, memory or passage length. Inspect a
  model for its Hugging Face page, dimensions, prompts and storage estimate.
  [Published scores](docs/benchmarks.md) come from Kit and public datasets.
  Estimates use the selected benchmark machine and scale with archive size.
- **Kit trial** runs the same 12 questions with known answers through one to
  three selected models on this machine. These questions are separate from
  the 470 published Kit queries. Approve any downloads before starting.
  Running a trial can evict a resident model.
- **Compare** uses two or three models on the same sample from a running
  AgentsView, msgvault, DocBank or Kata daemon. Select **Read sample** to
  load recent text. Enter a query and optionally mark relevant items.
  Compare keyword search, best-chunk vector similarity and reciprocal rank
  fusion. nDCG@10 measures how early relevant answers appear in the first
  ten hits. Unjudged queries show rankings without a score.
  Return to **Models** to discard the sample and results.
- **Usage** shows process CPU time, resident memory, GPU text batch time
  and embedding volume for this server. Linux devices with a single DRM
  utilization counter can also report device use and VRAM. Other work
  can affect these readings. Raw vector sizes exclude database overhead.
  Requests sent directly to Ollama are outside this server's totals.

From a second terminal, run `kennembed tui` and use the arrow keys and Enter
to test a cached model. Press q to quit. For JSON output, use
`kennembed status`, `kennembed models` or the following command.

```sh
kennembed benchmark --model bartowski/granite-embedding-30m-english-GGUF:F16
```

Add `--download` to fetch missing weights. Add `--corpus sample.json` to
supply documents and a query. `Relevant` lists zero-based document numbers.
Omit it to inspect rankings without assigning a score.

```json
{"Documents":["A rail ticket","An apple pie recipe"],"Query":"train fare","Relevant":[0]}
```

To rank recent messages from a running local AgentsView daemon, use
`kennembed benchmark --model nomic-embed-text --agentsview --query "reduce index size"`.
Kennembed discovers the daemon in `AGENTSVIEW_DATA_DIR` (default
`~/.agentsview`). It reads up to 16 recent messages from each of 24 sessions,
skipping sessions flagged for secrets, system messages, tool use and
thinking. The CLI prints the sample and unjudged rankings. Treat them as
private. The CLI also accepts a GGUF path or an `ollama:` reference as
`--model`.

App samples have limits of 256 items, 1,900 characters per item and
640,000 bytes of text. Kennembed reads local daemons only, skips read-only
mirrors and never starts another app. It does not change app settings
or rebuild an existing index.

Kennembed stores up to 30 days of hourly aggregates in `activity.sqlite`
under the server data directory. It saves about once a minute and on clean
shutdown. Group usage by setting the app’s embedding endpoint to the server
URL shown in the model details, for example
`http://127.0.0.1:8421/agentsview/v1` with `kennembed web --listen 127.0.0.1:8421`.
The local server accepts `agentsview`, `docbank`, `kata` and `msgvault` prefixes
for text embeddings. Clients can also send `X-Kenn-App` on the standard URL.
Unknown labels share one group.
This history contains no document text, queries, vectors or custom model
paths. CLI benchmark output includes your sample and should be treated as
private. Export is off by default.

## OpenTelemetry

Set the standard exporter variables on the server process before starting it.
This example exports traces and sends metrics every ten seconds to a local
OTLP receiver. Set `OTEL_SDK_DISABLED=true` to disable both.

```sh
OTEL_SERVICE_NAME=kennembed \
OTEL_METRICS_EXPORTER=otlp OTEL_TRACES_EXPORTER=otlp \
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \
OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
OTEL_METRIC_EXPORT_INTERVAL=10000 kennembed serve
```

Choose either signal independently. For gRPC, use `grpc` and the receiver’s
gRPC endpoint. An existing server keeps its startup settings. The web and
terminal clients do not reconfigure it. Embedded Go applications supply
their own OpenTelemetry providers.

- Graph `kennembed.request.duration` (seconds) by `kennembed.client`,
  `kennembed.model` and `kennembed.failed`. The same labels apply to counts
  of requests, inputs, tokens, vectors and float32 bytes (`kennembed.vector.size`).
- Compare `kennembed.process.cpu.time` and `kennembed.gpu.batch.time`
  (cumulative seconds) with `kennembed.process.memory` (resident bytes).
  On supported devices, `kennembed.device.memory` is VRAM in bytes and
  `kennembed.device.utilization` is a fraction from 0 to 1.
- Trace individual embedding requests and the encode calls within a trial.
  Span names use fixed routes. Custom paths and client labels collapse into
  common groups. Inputs, queries, vectors and raw errors stay out of exports.
  Configure credentials and resource attributes only for a trusted collector.

## Build from source

Use the Go version in go.mod, Bun 1.4.5, Node 24, Python 3, a C++ compiler, and Docker (with amd64 emulation on arm64 hosts) when staging Linux arm64. Stage the verified
runtime libraries and build the executable into the same directory.

```sh
python3 .github/scripts/stage-onnx.py --output .local/bundle
make build
.local/bundle/kennembed web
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
