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

## Compare models locally

Run `kennembed web` and open the loopback URL it prints. If Kennembed is already
running in the same data directory, the command connects to it. Otherwise it
runs in the foreground. A bare `kennembed` or `kennembed serve` still starts
the server. Use the same `--data-dir` on all commands if you set one.

- **Published benchmarks** shows Kit’s December 2026 measurements for ten
  models across five datasets and four machines. nDCG@10 scores how early
  relevant documents appear in the first ten results. Higher is better.
- **Compare** runs the same inputs through each selected text model locally.
  The built-in trial has 12 questions adapted from Kit guides. It is a quick
  check on your hardware, separate from the 470 published queries. Missing
  weights require explicit download approval. Running a trial can evict
  a resident model.
- **Models** shows cache status, file size, language coverage, context and
  dimensions. Compare also accepts a GGUF path or an `ollama:` reference.
  Supply any required query and document prefixes for custom models.
- **Activity** shows process CPU time, resident memory, GPU text batch time
  and embedding volume. Linux devices that expose a single DRM utilization
  counter can also show whole-device GPU use and VRAM. Other work can affect
  these readings. Vector storage estimates use four bytes per dimension
  and exclude database overhead.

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

In the web UI select **Sample from an application** to try an AgentsView
conversation export (JSONL), a Kata issue export (JSONL), or individual
Markdown and text files such as DocBank documents. Select a small export
and review the sample before running. The first 256 nonempty documents are
used, with limits of 4 MiB per request and 1,024 chunks. The server compares
BM25, best-chunk vector similarity and reciprocal rank fusion in memory.

Activity stores up to 30 days of hourly aggregates in `activity.sqlite`
under the server data directory. It saves about once a minute and on clean
shutdown. Known client labels from the optional `X-Kenn-App` header and
built-in model titles group the counts. Unknown names are grouped together.
This history contains no document text, queries, vectors or custom model
paths. CLI benchmark output includes your sample and should be treated as
private. No telemetry is uploaded.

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
