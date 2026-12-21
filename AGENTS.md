# Kennembed

- Keep the server loopback-only. Kit owns the client, discovery and installer.
- For inference or HTTP changes, consult [server invariants](embedserver/INVARIANTS.md). Regenerate changed contracts with `make openapi`.
- Use Kit UI components. Run `make web` before building Go binaries.
- Use synthetic samples and isolated data directories. Keep user content, paths and raw errors out of telemetry.
- Never run `roborev review` or a RoboRev skill unless explicitly requested.
