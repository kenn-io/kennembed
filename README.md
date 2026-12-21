# Kennembed

Run local text, image and face embeddings over a loopback HTTP API. Text runs
on llama.cpp with Metal, Vulkan, CUDA or CPU. ONNX Runtime handles images and
faces. Installed models work offline.

Kennembed was extracted from [Kit](https://github.com/kenn-io/kit/tree/500523f70281e9728953af921b9f71517464a689/kennembed).
It shares the protocol 2 runtime directory, configuration and model caches.
Kit still provides the Go client, installer and discovery packages. Direct
server users import `go.kenn.io/kennembed/embedserver`.

See the [installation guide](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md),
[HTTP contract](openapi.json) and [model comparison](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

## Choose a model

Run `kennembed web` and open the address it prints. The page suggests the next
embedding model for AgentsView, msgvault, Docbank or Kata, shows what it costs
to run, and lets you check the choice on your own searches.

- **The suggestion** is the fastest model built into Kenn apps whose search
  quality is within 0.03 of the best one, which is about 2 lost searches in 60.
  It skips models that need more than half of this computer's memory.
  It finds a running AgentsView and starts from the model you use now.
- **The chart** puts quality beside indexing time, index size or memory for ten
  models. Quality comes from [Kit's tests](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md)
  or from the public LMEB, RTEB and MTEB [benchmarks](docs/benchmarks.md).
- **The blind test** runs your searches through two models and hides which is
  which until you have picked. It reads up to 384 messages from your 24 latest
  AgentsView sessions, or files you choose: AgentsView or Kata JSONL exports,
  Markdown and text. The sample stays in memory and is dropped after 30 idle
  minutes. It skips sessions flagged for secrets, tool calls and thinking.
  Missing weights are downloaded only after you agree.
- **The switch steps** are the settings and commands for the app you picked.
- **Usage** shows processor and GPU time, memory and embedding volume by app.

If Kennembed is already running in the same data directory, `kennembed web`
connects to it. Otherwise it runs in the foreground. Pass the same `--data-dir`
to every command if you set one. `kennembed tui` shows live memory and model
status in a terminal. `kennembed status` and `kennembed models` print JSON.

Usage keeps up to 30 days of hourly totals in `activity.sqlite` under the
server data directory. Apps are named by the optional `X-Kenn-App` header, and
unknown names are grouped together. It holds no document text, searches,
vectors or model paths.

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

Use the Go version in go.mod, Bun 1.4.5, Node 24, Python 3 and a C++ compiler. Stage the verified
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
