# panoramic-go

Thin Go SDK (`pkg/panoramic`) and static `panoramic` CLI binary for **Panoramic View Labs**.

## Scope

- **Go SDK**: `context.Context` carrier, `log/slog` handler, OTel span attribute bridge, buffered JSONL sink, and HTTP/WebSocket header propagation (`traceparent` + `X-Panoramic-*`).
- **`panoramic` CLI** (used by shell scripts and CI):
  - `panoramic emit` / `panoramic gate stamp` — JSONL/OTLP emission from Zsh/Bash without shell JSON parsing.
  - `panoramic verify` — Unified Z3 `.smt2` proof certificate runner, `d2` (`--layout=elk --theme=0 --dark-theme=200 --pad=24`) / Mermaid drift checker, and `panoramic.catalog.v1` source-line anchor verifier.
  - `panoramic gates` — `Gates and Waits` collector over git/CI/issue events.
