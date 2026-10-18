# Go tool (GoReleaser)

GoReleaser's default names match `tuck.json` here, and it writes `<project>_<version>_checksums.txt`
automatically. You usually need **no manifest at all**: Tuck picks the right asset by name and uses the
checksums file. Add `tuck.json` to pin the exact names and get trust tier T2.

```yaml
# .goreleaser.yaml (excerpt)
builds:
  - env: [CGO_ENABLED=0]
    goos: [darwin, linux, windows]
    goarch: [amd64, arm64]
archives:
  - formats: [tar.gz]
    format_overrides:
      - { goos: windows, formats: [zip] }
checksum:
  name_template: "{{ .ProjectName }}_{{ .Version }}_checksums.txt"
```

Install: `tuck in owner/mytool`
