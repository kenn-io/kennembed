# Where the benchmark scores come from

`kennembed web` shows two kinds of quality score. Choose a benchmark that
resembles your workload. The local Kit trial uses separate questions.

## Kenn tests

Kit measured ten models in December 2026 with the compressed weights, prompts
and hybrid ranking that Kenn apps use. See the
[method, results and limits](https://github.com/kenn-io/kit/blob/main/docs/embedding-models.md).

## Public benchmarks

These rank the original weights on vector similarity alone. We picked three
that are in current use and cover search, because classification and clustering
scores say little about finding text.

| Benchmark | Why it is here | What we show |
| --- | --- | --- |
| [LMEB](https://arxiv.org/abs/2603.12572) (2026) | Tests memory retrieval across long conversations, documents and past work, which is close to AgentsView and Kata | Mean over its 22 datasets |
| [RTEB](https://huggingface.co/blog/rteb) (2025, [NeurIPS 2026](https://neurips.cc/virtual/2026/poster/139103)) | Adds private datasets so that models cannot train on the test | Mean over the 17 public datasets of its beta |
| [MTEB English v2](https://huggingface.co/spaces/mteb/leaderboard) (2025) | The benchmark most model cards report | Mean over its 10 retrieval datasets |

All values are nDCG@10 on a scale from 0 to 1, read on December 21, 2026.

| Model | LMEB | RTEB | MTEB |
| --- | --- | --- | --- |
| Nomic Embed Text v1.5 | 0.520 | | 0.480 |
| Granite Embedding 30M | 0.489 | | 0.518 |
| Arctic Embed XS | 0.504 | | 0.527 |
| EmbeddingGemma 300M | 0.560 ᵃ | 0.609 ᵇ | 0.557 |
| EmbeddingGemma 2 | | | 0.513 |
| Arctic Embed L v2.0 | 0.569 | | 0.586 |
| Qwen3 Embedding 0.6B | 0.546 | 0.610 ᵇ | 0.618 |
| Nemotron 3.5 Embed 1B | | 0.686 ᵇ | |
| Qwen3 Embedding 4B | 0.533 | 0.670 | 0.685 |
| Nemotron 3.5 Embed 8B | | 0.746 ᵇ | |

Unmarked scores are means of the per-dataset results in the
[MTEB results repository](https://github.com/embeddings-benchmark/results).
ᵃ comes from the LMEB paper and ᵇ from NVIDIA's
[Nemotron 3.5 paper](https://arxiv.org/abs/2612.02850), which reports its own
models. Where both sources cover a model, they agree within 0.002.

A blank means nobody has published a full run. A partial mean would not be
comparable, so we leave it out. RTEB's private scores are missing for half of
these models, so the table uses its public ones.
