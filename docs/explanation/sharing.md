---
type: Explanation
title: What clients share
description: Learn what clients share through a local Kennembed process and why an index depends on the model that produced its vectors.
generated: { by: codex/gpt-6, at: "2026-12-19T21:46:26Z" }
---

# What clients share

A local server can serve several apps. Kit discovers the process through a
runtime record in the data directory. An owner lock prevents two servers
from managing that directory at once. Protocol version 2 describes how an
app recognizes the server. The bundle has its own release version.

## Three different kinds of reuse

**Files.** Resolving a Hugging Face reference populates llama.cpp's cache.
An offline resolution checks whether those files are available. Moving the
runtime directory alone doesn't move that cache.

**Loaded models.** The first embedding request loads the model. A health
check can succeed before that happens. Subsequent requests can use the
resident model. With one resident slot, clients alternating between two
models may spend time reloading weights.

**Results.** Two clients using the same process can still compute the same
vector twice. The normal server accepts inference requests. A Go application
can separately configure the [proxy and its optional text cache](../../embedserver/proxy.go).
Each client controls its own index, source permissions and links to originals.

## Why model identity matters

An index stores coordinates in a particular vector space. Two models can
both return 384 numbers while assigning different meanings to every axis.
Keep the model identity, preprocessing and role conventions with the index.
If you change models, rebuild the affected index before comparing new
queries to stored vectors.

A paired model binds text and image encoders trained to work together. The
full ID ties the recipe to the weights. A new pair can require a new index
even if its friendly name stays the same.

[All documentation](../index.md)
