---
type: Guide
title: Check a Kennembed setup as a coding agent
description: Check a local Kennembed installation, verify inference with synthetic inputs and report which server the app uses.
generated: { by: codex/gpt-6, at: "2026-12-19T21:46:26Z" }
---

# Check a Kennembed setup as a coding agent

Use this checklist when asked to set up local embeddings or diagnose an app
that cannot reach its server. Start with the smallest check that answers the
question.

1. Identify the app, its configured endpoint, model, dimensions and whether
   the app manages the process. If an endpoint exists, [check its identity](operate.md#connect-to-a-running-server)
   before starting anything. A successful ping establishes reachability only.
2. For an existing installation, run the bundle's `--version-json` and
   `--offline --resolve-model MODEL` with the intended reference. A missing
   model may require a download. Check size and authorization before fetching.
3. If installation is needed, use the [verified bundle instructions](../get-started/first-search.md#1-install-the-bundle).
   Keep the native libraries together. For an isolated test, use a temporary
   home, a fresh data directory and a dynamically assigned loopback port.
4. Use synthetic inputs for [one inference check](../get-started/first-search.md#3-compare-two-answers).
   Substitute the actual port. Check the vector count and expected dimensions
   for the selected model. The tutorial's 384 applies to its Granite model.
5. Report the endpoint, bundle version, model, observed vector width and
   whether the requesting app used that endpoint. State any check you skipped.
   Stop only test processes you launched and remove temporary test files.
   Leave an existing server and the user's indexes intact.

[All documentation](../index.md)
