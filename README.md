# KubePeep

[![Latest Release](https://img.shields.io/github/v/release/fvmoraes/kubepeep?sort=semver&label=release&logo=github)](https://github.com/fvmoraes/kubepeep/releases/latest)
[![Release pipeline](https://github.com/fvmoraes/kubepeep/actions/workflows/release.yml/badge.svg)](https://github.com/fvmoraes/kubepeep/actions/workflows/release.yml)

KubePeep is a local Kubernetes dashboard with a native desktop window (Wails)
and a loopback web mode. Both share a Go backend and an embedded React
interface. It uses your existing kubeconfig and Kubernetes RBAC identity.

Inspect workloads, Pods, Events, networking, storage, configuration, access
control, Helm releases and Gateway API resources. Pin native resources or CRDs
as custom views for each context. Lists use compact initial columns, saved
column preferences and automatic inventory refresh every 5 seconds (metric
rows every 15 seconds); details open in a
fixed bottom overlay occupying 70% of the window height.

Read bounded logs and use restart, scale, Pod deletion, port-forward, exec and
YAML editing on supported native resource pages when authorized. ConfigMaps and
Secrets can be edited through explicit YAML reads, preserving UTF-8/Base64
fields. Secret values and YAML documents are not cached or persisted. Dynamic
resource views provide read-only YAML. The Metrics API is optional.

See the [current product scope](docs/reference/product-spec.md) for the resource
catalog and supported operations, and the [resource workspace guide](docs/guides/resource-workspaces.md)
for configuration, navigation, editing and custom views.

## Install and run

Choose a package from [GitHub Releases](https://github.com/fvmoraes/kubepeep/releases/latest).
See [downloads, checksum verification and removal](docs/download.md) for
Windows, Linux and macOS, including installation from an explicit version.

```sh
kubePeep                     # native window in desktop builds
kubePeep serve               # web mode on 127.0.0.1
kubePeep doctor              # sanitized local and cluster diagnostics
kubePeep version
```

Linux system packages install the command as `kubepeep`; CLI archives and
scripted installs use `kubePeep`. Use the spelling provided by your package.

Common options are `--kubeconfig PATHS`, `--context NAME`, `--namespace NAME`,
`--port 1024-65535` and `--no-browser`. Use `kubePeep --help` for the full CLI.
`status` and `stop` control the web instance; closing the desktop window ends
its sessions. A plain CLI build opens web mode when run without a subcommand.

Requirements: a working kubeconfig, its configured credential plugins, and
permission to access the resources you need. Desktop packages also require
their platform's native WebView libraries. Node.js and a database server are
not runtime requirements.

## Data and security

Local configuration, SQLite preferences and operational logs live in
`~/.kubePeep/` on Unix or `%LOCALAPPDATA%\kubePeep\` on Windows. Kubeconfig
contents, Secret values, container logs and terminal traffic are not persisted
there. Explicit kubeconfig import can merge supplied content into the platform's
standard Kubernetes config file; SQLite stores only the source path. Updates
and data removal require explicit actions.

The local API enforces Host/Origin checks, CSRF and bounded requests. Kubernetes
authorizes each operation; mutable actions are checked again immediately before
execution. Read the [security model](docs/reference/security.md) and
[RBAC requirements](docs/reference/rbac-requirements.md) for the precise contracts.

## Development

```sh
make web-install
make verify
make dev-desktop             # requires the Wails CLI and native dependencies
```

The [development guide](docs/guides/development.md) documents toolchain versions,
builds, test gates, repository layout and private artifacts. Desktop details
are in the [desktop build guide](docs/guides/desktop-build.md).

**Golden rule: commit only. Never push automatically.** Run
`./scripts/security_check.sh HEAD` before committing; use an approved GitHub
commit identity as documented in [security](docs/reference/security.md#11-repositório-e-cadeia-de-desenvolvimento).
Publishing requires a separate, explicit user decision.

Start at the [documentation index](docs/README.md) for guides, architecture and
API contracts. Dated implementation reports live in the
[documentation archive](docs/archive/README.md).

## Troubleshooting

- Run `kubePeep doctor --json` for sanitized diagnostics. Repair missing
  kubeconfig credential plugins in your Kubernetes environment.
- For the web server, `kubePeep status` reports the active port. An explicitly
  requested occupied port fails; omitting `--port` allows the default range.
- Cluster-offline, RBAC-denied and missing-metrics states are independent.
  Refresh permissions after an RBAC change; an unavailable optional block does
  not make the local application unhealthy.
- If the desktop window cannot open, check the platform dependencies in the
  [build guide](docs/guides/desktop-build.md). `kubePeep serve` provides web mode.

## License

Apache License 2.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and
[third-party notices](THIRD_PARTY_NOTICES.md).
