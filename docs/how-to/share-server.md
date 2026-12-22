---
type: Guide
title: Share one server with other computers
description: Run Kennembed on the computer with the GPU, connect msgvault, Kata and Docbank from another one, and see what each app does while the server is off.
generated: { by: claude-code/claude-opus-5-6, at: "2026-12-22T13:36:40Z" }
---

# Share one server with other computers

One computer with a good GPU can make the embeddings for apps on your other
computers. In this guide, `studio.example.ts.net` has the GPU and a second
computer runs the apps. Both are on the same Tailscale network.

Kennembed still listens only on its own computer. Tailscale Serve accepts
HTTPS from your network and passes it on, and Kennembed checks a key on
every request. The apps send the text they index, and your searches, to the
Studio.

## Set up the Studio

Check that `kennembed --help` lists `--allowed-hosts`. Then make a key file
that only you can read. This won't replace an existing key:

```sh
(set -C; umask 077; mkdir -p ~/.config/kennembed; openssl rand -hex 32 > ~/.config/kennembed/api.key)
```

Start the server with your Studio's own name:

```sh
KENNEMBED_API_KEY_FILE=~/.config/kennembed/api.key kennembed \
  --data-dir ~/.kenn/embeddings-shared \
  --listen 127.0.0.1:18998 \
  --allowed-hosts studio.example.ts.net
```

Kennembed does not restart by itself, so keep this terminal open and run the
command again after the Studio restarts.

Set the key and these options on this command, not in your shell profile or
`~/.kenn/kennembed.toml`. Apps on the Studio start their own server, which
reads both, and they send no key. The separate data directory keeps them from
finding this one. If both servers run, each loads its own copy of the model.

In another terminal, point Tailscale Serve at the port:

```sh
tailscale serve --bg 18998
```

Copy the key file to the same path on the other computer. The user that runs
the apps must own it, with mode `600`. From that computer, ask for one
embedding. The first request can be slow because it downloads the model
(about 63 MB).

```sh
curl -fsS https://studio.example.ts.net/v1/embeddings \
  -H "Authorization: Bearer $(cat ~/.config/kennembed/api.key)" \
  -H 'Content-Type: application/json' \
  -d '{"model":"bartowski/granite-embedding-30m-english-GGUF:F16","input":"a train ticket"}'
```

A 401 means the key is missing or wrong. A 403 means the name isn't in
`--allowed-hosts`, or the request came from a web page on another site.

## Connect the apps

The examples use Granite 30M, an English model that returns 384 numbers per
text. Use one model for all three apps, because the server keeps one loaded
by default. Switching an app to another model rebuilds its index.

### msgvault

In `~/.msgvault/config.toml`:

```toml
[vector]
enabled = true

[vector.embeddings]
endpoint = "https://studio.example.ts.net/v1"
model = "bartowski/granite-embedding-30m-english-GGUF:F16"
dimension = 384
max_input_chars = 510
```

Then store the key, restart the daemon and build the index:

```sh
msgvault credentials set vector.embeddings --from-file ~/.config/kennembed/api.key
msgvault daemon restart
msgvault embeddings build --full-rebuild --yes
```

### Kata

In `~/.kata/config.toml`, then run `kata daemon restart`:

```toml
[search.embeddings]
local = false
base_url = "https://studio.example.ts.net/v1"
model = "bartowski/granite-embedding-30m-english-GGUF:F16"
dims = 384
api_key_file = "~/.config/kennembed/api.key"
```

Keep `dims`; Kata expects 768 without it.

### Docbank

`docbank processing local --embedding-server` can't send a key, so its check
gets a 401 and it keeps your current setup. You need an embedding profile
written by hand. These are only the parts that point it at the Studio:

```toml
[embedding_profiles.semantic.embedder]
api = "kit"
base_url = "https://studio.example.ts.net/v1"
model = "bartowski/granite-embedding-30m-english-GGUF:F16"
dims = 384
fingerprint_salt = "granite-30m-f16"
api_key = { file = "~/.config/kennembed/api.key" }

[embedding_profiles.semantic.runtime]
allowed_cidrs = ["100.64.0.0/10", "fd7a:115c:a1e0::/48"] # Tailscale addresses
proxy_mode = "disabled"
```

The rest of the profile, including its fingerprints, chunk size and consent,
must match this model. Follow
[Docbank's embedding reference](https://github.com/kenn-io/docbank/blob/main/docs/configuration.md#embedding-workers-and-credentials).

## While the Studio is off

Word search keeps working in all three apps.

| App | Search | New items |
| --- | --- | --- |
| msgvault | The default is word search. In the HTTP API, `mode=auto` falls back to it and gives a `fallback_reason`. `vector` and `hybrid` fail. | Wait for the next `msgvault embeddings build` or scheduled run. |
| Kata | The default falls back to word matches and says so. `--hybrid` and `--semantic` fail with a 503. | Wait and retry on their own, at most 5 minutes apart. |
| Docbank | The default falls back to word matches and prints a `degraded:` line. | Wait and retry on their own, at most 10 minutes apart. |

A search that tries the Studio first can pause before it falls back: up to 3
seconds in Kata and, by default, 30 seconds in msgvault's `mode=auto`.
