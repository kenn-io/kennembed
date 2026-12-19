---
type: Guide
title: Run your first local search
description: Install the Kennembed bundle, load Granite 30M and compare two answers with a local Python search.
generated: { by: codex/gpt-6, at: "2026-12-19T21:46:26Z" }
---

# Run your first local search

Which sentence answers “Where is my train?” We'll ask Kennembed for three
vectors and compare them in Python. The only text we send is the example
below. You'll need a terminal, Python 3.8 or later and an internet connection to
download the bundle and about 63 MB of model weights.

If an app already runs Kennembed, [check that server first](../how-to/operate.md#connect-to-a-running-server).
For a fresh installation, start in an empty directory.

## 1. Install the bundle

Download `SHA256SUMS` and **one** archive from
[Kit's Kennembed v0.3.0 release](https://github.com/kenn-io/kit/releases/tag/kennembed%2Fv0.3.0).
Kit published this version before the server moved to its own repository.

| System | Archive |
| --- | --- |
| macOS on Apple silicon | `kennembed_0.3.0_darwin_arm64.tar.gz` |
| Linux x86-64 | `kennembed_0.3.0_linux_amd64.tar.gz` |
| Linux ARM64 | `kennembed_0.3.0_linux_arm64.tar.gz` |
| Windows x64 | `kennembed_0.3.0_windows_amd64.zip` |
| Windows ARM64 | `kennembed_0.3.0_windows_arm64.zip` |

Keep the libraries beside the executable. Run the commands for your system
from the directory with the two downloads. Stop if verification fails.

**macOS**

```sh
archive=kennembed_0.3.0_darwin_arm64.tar.gz
grep " $archive\$" SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf "$archive" && ./kennembed --version-json
```

**Linux** (change `amd64` to `arm64` on ARM)

```sh
archive=kennembed_0.3.0_linux_amd64.tar.gz
grep " $archive\$" SHA256SUMS | sha256sum -c - &&
  tar -xzf "$archive" && ./kennembed --version-json
```

**Windows PowerShell** (change `amd64` to `arm64` on ARM)

```powershell
$archive = 'kennembed_0.3.0_windows_amd64.zip'
$hash = (Get-FileHash $archive -Algorithm SHA256).Hash
if ("$hash  $archive" -notin (Get-Content SHA256SUMS)) { throw 'Checksum mismatch' }
Expand-Archive $archive -DestinationPath bundle
Set-Location bundle
.\kennembed.exe --version-json
```

For this release, the JSON should include `"version":"0.3.0"`. In the next steps PowerShell
users can substitute `.\kennembed.exe` for `./kennembed` and `py -3` for `python3`.

## 2. Fetch the model and start the server

Run these commands one at a time. The first prints the path to the downloaded
GGUF file. The second uses that model for requests that omit a model name.

```sh
./kennembed --resolve-model bartowski/granite-embedding-30m-english-GGUF:F16
./kennembed --listen 127.0.0.1:8765 --model bartowski/granite-embedding-30m-english-GGUF:F16
```

Leave the server running. Look for `http://127.0.0.1:8765/v1` in the terminal.
If the port or data directory is busy, see [startup errors](../reference/server.md#troubleshooting).

## 3. Compare two answers

In a second terminal, save this as `search.py`. It uses only the Python
standard library. The health check runs before the first embedding request.

```python
import json
import math
from urllib.request import Request, urlopen

host = "http://127.0.0.1:8765"
with urlopen(host + "/api/ping", timeout=5) as response:
    print("Ready:", json.load(response)["ok"])

texts = [
    "Where is my train?",
    "Check the departure board at the station.",
    "Fold the flour into the batter.",
]
request = Request(
    host + "/v1/embeddings",
    data=json.dumps({"input": texts}).encode(),
    headers={"Content-Type": "application/json"},
)
with urlopen(request, timeout=120) as response:
    vectors = [row["embedding"] for row in json.load(response)["data"]]

query, *answers = vectors
print("Dimensions:", len(query))
for text, answer in zip(texts[1:], answers):
    dot = sum(x * y for x, y in zip(query, answer))
    score = dot / (math.hypot(*query) * math.hypot(*answer))
    print(f"{score:.3f}  {text}")
```

```sh
python3 search.py
```

One Apple silicon run printed the following output.

```text
Ready: True
Dimensions: 384
0.756  Check the departure board at the station.
0.549  Fold the flour into the batter.
```

The first embedding request can take longer while the model loads. The higher cosine
score means the station sentence is closer to the question. Check the
ordering rather than the exact decimals.

Press **Ctrl+C** in the server terminal when you're done. The model stays
cached. Next, [run offline or connect an app](../how-to/operate.md).

[All documentation](../index.md)
