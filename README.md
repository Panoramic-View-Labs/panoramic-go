# panoramic-go

Thin Go SDK (`pkg/panoramic`), generated OTel-inspired `semconv` constants, and `panoramic` CLI binary for **Panoramic View Labs**.

## Packages & CLI

- `semconv` — Generated `panoramic.*` constants and `MetricSafeAttributes` map from [`Panoramic-View-Labs/spec`](https://github.com/Panoramic-View-Labs/spec).
- `pkg/panoramic` — `Event` (`panoramic.event.v1`), `MetricLabels()`, `Carrier` (`context.Context`, HTTP headers, subprocess env), `WriterSink` / `FileSink` (`PANORAMIC_SINK` / `ZDOTS_APP_LOG`), and `SlogHandler`.
- `pkg/panoramic/verify` — Unified verification for Z3 `.smt2` proof certificates (`panoramic.proof.v1`), D2 diagrams (`--layout=elk --theme=0 --dark-theme=200 --pad=24`), and `panoramic.catalog.v1` source anchors.
- `cmd/panoramic` — `panoramic emit`, `panoramic verify <z3|diagrams|catalog>`, `panoramic env`.

## Quick Verification

```sh
go vet ./...
go test -race ./...
go run ./cmd/panoramic emit --journey j-1 --run r-1 --workflow demo --flow demo.v1 --checkpoint start --service demo
```
