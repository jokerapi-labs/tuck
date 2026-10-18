# Security policy

Tuck downloads and installs executables, so security reports are taken seriously.

## Reporting a vulnerability

Please use GitHub's private vulnerability reporting on this repository
(Security tab, "Report a vulnerability"). Do not open a public issue. Expect an
acknowledgement within 72 hours.

## In scope

Checksum or digest verification bypass, unsafe archive extraction (path traversal,
symlink/hardlink escape, resource exhaustion), credential leakage (tokens sent to the
wrong host, or appearing in output), moved-tag or repository-identity checks that can be
bypassed, and spec/manifest parsing flaws.

## Supported versions

The latest release only, until 1.0.
