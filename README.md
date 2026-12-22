# panoramic-go

Thin Go SDK (`pkg/panoramic`), generated OTel-inspired `semconv` constants, shell shim (`shell/panoramic.sh`), and `panoramic` CLI binary for **Panoramic View Labs**.

## Packages & CLI

- `semconv` — Generated `panoramic.*` constants and `MetricSafeAttributes` map from [`Panoramic-View-Labs/spec`](https://github.com/Panoramic-View-Labs/spec).
- `pkg/panoramic` — `Event` (`panoramic.event.v1`), `MetricLabels()`, `Carrier` (`context.Context`, HTTP headers, subprocess env), `WriterSink` / `FileSink` (`PANORAMIC_SINK` / `ZDOTS_APP_LOG`), and `SlogHandler`.
- `pkg/panoramic/verify` — Unified verification for Z3 `.smt2` proof certificates (`panoramic.proof.v1`), D2 & Graphviz `.dot` diagrams, and `panoramic.catalog.v1` source anchors.
- `pkg/panoramic/gates` — `Gates and Waits` stamps (`panoramic.gate.v1`) from git commits or explicit tool evidence.
- `pkg/panoramic/pgingest` — Idempotent `panoramic.event.v1` JSONL-to-`panoramic-pg` SQL loader.
- `shell/panoramic.sh` — Thin Zsh/Bash shim calling `panoramic`.
- `cmd/panoramic` — `panoramic emit`, `panoramic gates stamp`, `panoramic ingest-pg`, `panoramic verify <z3|diagrams|catalog>`, `panoramic env`.

## Quick Verification

```sh
go vet ./...
go test -race ./...
```
