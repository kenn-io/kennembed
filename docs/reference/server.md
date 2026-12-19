---
type: Reference
title: Server reference
description: Look up server settings, HTTP endpoints and common startup and inference errors.
generated: { by: codex/gpt-6, at: "2026-12-19T21:46:26Z" }
---

# Server reference

Run `./kennembed` to serve in the foreground. Run `./kennembed --help` for
the flags in your build. The [OpenAPI document](../../openapi.json) defines
the wire format for this checkout.

## Configuration

A flag overrides its environment variable, which overrides the TOML file.
The default file is `~/.kenn/kennembed.toml`. Select another with `--config`.
Relative paths in TOML resolve from the file's directory. For each setting,
replace underscores with hyphens for the flag and uppercase the key after
`KENNEMBED_` for the environment variable. For example, `data_dir` maps to
`--data-dir` and `KENNEMBED_DATA_DIR`.

| TOML key | Default | Purpose |
| --- | --- | --- |
| `listen` | `127.0.0.1:0` | Loopback TCP address. Port zero asks the OS to select a port. |
| `data_dir` | `~/.kenn/embeddings` | Runtime record and owner lock |
| `library` | Beside the executable | ONNX Runtime library path |
| `model` | `nomic-embed-text` | Default model for unnamed OpenAI-style text requests |
| `max_gpu_batches` | 2 | Concurrent GPU inference batches across models |
| `max_resident_models` | 1 | Resident text models or pairs |
| `max_concurrent_loads` | 1 | Simultaneous model loads |
| `max_pending_requests` | 0 | In-flight inference requests |
| `max_pending_inputs` | 0 | In-flight inputs, including images and face boxes |
| `max_pending_tokens` | 0 | In-flight text tokens |
| `requests_per_second` | 0 | Average inference rate with a one-second burst |

Zero disables each of the last four limits. The `--version-json`,
`--probe-gpu` and `--resolve-model MODEL` commands print a result and exit.
Use `--offline` with `--resolve-model` to check local availability.

## Routes

| Request | Use |
| --- | --- |
| `GET /api/ping` | Check identity, protocol, process ID and load before inference |
| `GET /v1/models` | List advertised capabilities |
| `GET /v1/models/{id}` | Discover a text/image pair and its bound model ID |
| `POST /v1/embeddings` | Embed text with OpenAI-style `input` and read `data[].embedding` |
| `POST /v1/embed` | Send a model and role-tagged `inputs` using the Kit contract |
| `POST /v1/faces` | Process faces with the installed face assets |

The standalone loopback server and the optional Go proxy expose different
routes. The proxy's cache lookup requires a configured gateway.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| `cannot own` | An existing process may own the data directory. Connect to it or choose a fresh directory. Changing only the port leaves the same lock. |
| Address already in use | Start with `--listen 127.0.0.1:0` and copy the URL from stderr. |
| Native library fails to load | Check the archive architecture and extract the full bundle together. |
| 403 | Use the loopback address directly and check the request Host and Origin. |
| 404 on ping | Use `/api/ping` at the server root. Remove the `/v1` prefix. |
| 409 `vector_space_mismatch` | Rediscover the pair and check your index identity before rebuilding. |
| 413 or 415 | Reduce the payload for 413. For 415 check JSON content type and model support for the input. |
| 424 | Check the server log and verify required model files with offline resolution. |
| 429 | Honor `Retry-After` and reduce concurrency. |

[All documentation](../index.md)
