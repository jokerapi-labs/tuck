# Contributing

- Go 1.26+ (the toolchain in `go.mod` is downloaded automatically). `go test -race ./...` must pass; `go vet ./...` must be clean.
- Security controls (verification, extraction, redirects, credentials) need a test that
  fails when the control is removed. Prefer table-driven tests; use `httptest` fakes, never
  the real network.
- Behaviour changes to the spec grammar, trust model, manifest, or lockfile need an RFC in
  `docs/rfcs/` first.
- Keep dependencies minimal; new ones need justification in the PR.
- Licensed Apache-2.0; contributions are accepted under the same license.
