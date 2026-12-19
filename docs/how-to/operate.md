---
type: Guide
title: Operate a local server
description: Connect an app to Kennembed, configure a local server, prepare models for offline use and select a text and image pair.
generated: { by: codex/gpt-6, at: "2026-12-19T21:46:26Z" }
---

# Operate a local server

The commands below use a POSIX shell in the extracted bundle directory.
For the first install, follow the [search tutorial](../get-started/first-search.md).

## Connect to a running server

Look for the URL Kennembed printed at startup. The default port is assigned
by the OS. For example, if the URL ends in `:8765/v1`, run:

```sh
base=http://127.0.0.1:8765/v1
curl -fsS "${base%/v1}/api/ping"
curl -fsS "$base/models"
```

Check for `"ok":true`, service `kit-embed` and protocol version `"2"`.
The model list describes capabilities. To check actual inference, send a
small request using a model you've already installed.

```sh
curl -fsS "$base/embeddings" -H 'Content-Type: application/json' \
  -d '{"model":"bartowski/granite-embedding-30m-english-GGUF:F16","input":"a train ticket"}'
```

For an OpenAI-compatible embedding client, set its base URL to the printed
URL including `/v1`, then select the same model and dimensions used by the
index. If it asks for the complete endpoint instead, use `$base/embeddings`.
When a Kenn app manages its own local service, let it discover the server
through [Kit's embedlocal package](https://pkg.go.dev/go.kenn.io/kit/embedlocal).
Each app still needs its own search settings.

## Start with a fixed configuration

Save the following in a new file named `local.toml` in the bundle directory.

```toml
listen = "127.0.0.1:8765"
model = "bartowski/granite-embedding-30m-english-GGUF:F16"
max_resident_models = 1
```

```sh
./kennembed --config ./local.toml
```

Run only one server per data directory. For a separate test instance, choose
a fresh directory and let the OS select a free port. The test instance can
still use the same model cache.

```sh
./kennembed --config ./local.toml --data-dir ./test-data --listen 127.0.0.1:0
```

Press Ctrl+C in the terminal that started your instance. Wait for shutdown
before reusing its directory.

## Prepare for offline use

While connected, resolve each model you need. Check the same reference
offline under the account that will run the server.

```sh
model=bartowski/granite-embedding-30m-english-GGUF:F16
./kennembed --resolve-model "$model"
./kennembed --offline --resolve-model "$model"
LLAMA_ARG_OFFLINE=1 ./kennembed --model "$model" --listen 127.0.0.1:8765
```

The flag applies to resolution. The environment variable controls llama.cpp
downloads during serving. Run the [search example](../get-started/first-search.md#3-compare-two-answers)
again to confirm that the weights also load.

For a local GGUF, pass its absolute path to `--model`. For a GGUF already
in Ollama's store, use `--model ollama:<name>:<tag>` with the actual name
and tag. Check compatibility before switching an existing index.

## Choose a text and image pair

To compare JPEGs with text, use a paired model. Discover the recipe without
downloading the weights:

```sh
curl -fsS "$base/models/nomic-embed-multimodal-v1.5"
```

After reviewing the [pair requirements and downloads](https://github.com/kenn-io/kit/blob/main/docs/kennembed.md#paired-text-and-image-models),
run `./kennembed --resolve-model nomic-embed-multimodal-v1.5`. Save the
full `model` ID returned by discovery with the index. Send that ID to
`POST /v1/embed` for both JPEG documents and text queries. Apply the
advertised role prefixes once. See the [wire format](../../openapi.json).

[All documentation](../index.md)
