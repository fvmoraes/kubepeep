# Changelog

All notable changes to KubePeep are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
versions follow [Semantic Versioning](https://semver.org/) **without the `v`
prefix** (official tags: `1.4.2`, `1.4.3`, …), and entries are generated
automatically from Conventional Commits by `.github/workflows/release.yml`.

## [0.14.2] - 2026-12-21

## Changed
- Merge pull request #64 from fvmoraes/feat/image-cves-trivy
- Add a Pods CVE column (fixable HIGH orange/CRITICAL yellow) and a Security CVEs verification window
- Read trivy-operator image VulnerabilityReports (fixable HIGH/CRITICAL only) with not-collected vs zero state

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.14.1...0.14.2

## [0.14.1] - 2026-12-21

## Changed
- Merge pull request #63 from fvmoraes/plan/product-evolution-0.14.0
- Fix workflow shellcheck findings (array index expansion and mkdir mode)
- Add inline data decode/edit/rollback and bulk delete for ConfigMaps and Secrets
- Add an architectural dependency test keeping AI adapters and gateway free of Kubernetes clients and actions
- Document the AI Investigation BETA architecture, security boundaries and send flow
- Add visual and accessibility E2E for the AI analysis preview panel across widths and keyboard
- Add the explicit AI analysis preview panel with send-once consent and keep-local, gated to complete runs
- Expose the alias-only AI preview and consent-bound analysis over the local API with a shared run coordinator
- Add gateway orchestration caching the exact consented preview by hash with session discard
- Add the alias-only preview report with consent-binding hash, cost estimate and shared/not-included categories
- Add the loopback-only HTTP egress transport with timeout and an end-to-end simulated Ollama path
- Add the AI egress gateway with payload-bound send consent, cost ceiling and zero egress before consent
- Add pure Ollama request builders, response decoding and a simulated loopback server contract
- Add the Ollama loopback-only endpoint guard, immutable descriptor and typed error categories
- Add the AI Investigation BETA settings card with an accessible enablement dialog and credential lifecycle
- Wire the AI settings core into the local API with lazy vault resolution and consented memory fallback
- Add the Linux Secret Service vault adapter with a protected DH session and offline fake-bus tests
- Add lazy 15-minute idle expiry and transactional credential rotation with local reconciliation
- Add the aisettings core: vault contract, enablement consent, credential lifecycle and immediate revocation
- Add pure alias-only investigation tools with prompt-injection and replay canaries
- Add aiexport architectural isolation test and disconnected-transport preview validation
- Add E2 Node pressure rule gated by express authorization
- Project Gateway listener TLS certificateRefs via the internal-only layer for C1/C2
- Add the aiexport leaf: minimized alias-only export DTO, classification and ephemeral preview
- Project Ingress TLS secret refs via an internal-only layer for the C1/C2 secret inventory
- Refine S1 reciprocal binding match by claim UID to reject recycled names
- Add accessibility E2E for the investigation: keyboard, live status, text badges, widths, reduced motion
- Exclude authorization reviews (SSAR) from the audit read-only proof
- Extend the Kind collection probe with optional audit-log read-only verification
- Add W4 rule correlating liveness probes with container restarts
- Document the entrypoint layout and the Wails root-main requirement
- Add N3 HTTPRoute condition rules from supplemental HTTPRoute collection
- Add E2 rule for namespaces stuck terminating from supplemental namespace collection
- Add W4 rule for named Service targetPorts unresolved by backing pods
- Add opt-in real-Kind probe validating async collection read-only, RBAC and cancel
- Add E2 rule for ResourceQuota usage near the hard limit
- Add N3 Gateway condition rules from supplemental Gateway API collection
- Add E2 rule for replica concentration on a single node
- Add N3 rule for Ingress backends whose Service is not visible in scope
- Add W4 rule for regular containers with neither requests nor limits
- Add W5 HPA scaling rules from supplemental HorizontalPodAutoscaler collection
- Add E2 resilience rule for PodDisruptionBudgets with no disruption margin
- Extend async collection to supplemental domains and add the S1 storage inventory rule
- Add visual E2E tests for the Environment collection flow in the overview
- Add Escape-to-cancel keyboard support and an Investigation tab visual E2E test
- Add the Resource investigation panel to the workspace Investigation tab
- Embed the Environment investigation in the cluster overview
- Add Environment collection flow component with bounded polling, cancel and partial summary
- Add investigation findings presentation component and complete the collection client surface
- Expose async Environment collection over HTTP with progress polling and cancellation
- Add async Environment collection contract and authorized metadata-only verification adapter
- Add C1 secret inventory aggregate with explicit indirect-reference gaps
- Expand the local rule catalog with W3 batch states, N2 endpoint readiness and S3 claim consumers
- Add C1 config inventory and C2 pending references with structural ConfigMap/Secret refs (G1)
- Expand the local rule catalog with W1 pod attention, E1 warning events and S2 PVC phase
- Add Environment domain aggregation and the N1 service-selector rule with six-state fixtures
- Add a local Run contract with two-hop neighborhood scoping, budget and idempotent cancel
- Expose the local six-state investigation under a CSRF-protected POST with cached-index cost parity
- Project deterministic local findings with six certainty states separated from coverage and impact
- Carry object UID through the local index and match owners and events by UID
- Keep interactive-first admission active without the metrics endpoint
- Replay shared watch snapshots once without overflowing the live delta queue
- Check SSE bounds per event and reuse a fresh confirmed Pod revision on navigation
- Stop warm cycles on throttling or hidden tabs and signal incomplete metrics coverage
- Restrict RBAC hints to explicit denials for the selected target
- Flush deltas after snapshot delivery, bound previews by bytes and release cancelled admissions safely
- Isolate manual CLI provenance pilot and pin offline verifier identity (12)
- Preview a bounded, local support report from cached diagnostics (11)
- Count active metrics collections in the local traffic report
- Prove the session lifecycle end to end and name every denial (10)
- Budget background refreshes under 429 pressure (09)
- Close the stream and collection incidents of phase 0 (08)
- Suggest the next permitted read in Investigation (07)
- Name the denied capability at the point of failure (06)
- Make the known-namespace path primary when listing is denied (05)
- Run the restored 50x10 browser probes on every push (T2)
- Derive source-build identity from VCS metadata (04)
- Restore keyboard focus after Escape in the kubeconfig dialog (03)
- Accept every sidebar navigation group in preferences (03B)
- Report zero-acceptance bulk outcomes as failures (02)
- Stop treating failed metric collections as pending (01)
- Keep authorized PVCs visible when Nodes reads are denied (01A)
- Restore opt-in Kind browser probes with explicit All-scope contract

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.14.0...0.14.1

## [0.14.0] - 2026-12-19

## Added
- feat(namespaces): namespace inicial válido no modo List All

## Changed
- Merge pull request #62 from fvmoraes/fix/performance-metrics-namespace-scope
- ci: Go 1.26.12 nos runners para o scan de vulnerabilidades
- test(metrics): propriedades de performance como contrato testado
- perf(ui): métricas da tabela de Pods coletadas por namespace das linhas
- chore(deps): toolchain go1.26.12, x/net 0.64.0 e react-router 8.5.5
- docs: contrato de métricas com retenção e namespace inicial em List All
- perf(metrics): coleta paralela limitada e retenção de amostra por 120s
- test(metrics): baseline benchmark e plano de resiliência de métricas

## Fixed
- fix(deps): cross-spawn 7.1.2, minimatch 11.0.19 e semver 6.3.2 no lockfile
- fix(ui): amostras de métricas sobrevivem a falhas e trocas de amostra

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.13.2...0.14.0

## [0.13.2] - 2026-12-01

## Fixed
- fix(ui): facilitar a confirmação do rollback de imagens
- fix(ui): facilitar a confirmação do rollback de imagens

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.13.1...0.13.2

## [0.13.1] - 2026-12-01

## Fixed
- fix(ui): padronizar carregamento e edição de YAML
- fix(ci): estabilizar teste de inicialização nativa
- fix(ui): padronizar carregamento e edição de YAML

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.13.0...0.13.1

## [0.13.0] - 2026-11-30

## Added
- feat: aprimorar edição, escopos e histórico de recursos
- feat: aprimorar edição, escopos e histórico de recursos

## Fixed
- fix: liberar o foco do catálogo antes da busca global
- fix: usar a busca atual ao pressionar Enter no Ctrl+K

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.12.1...0.13.0

## [0.12.1] - 2026-11-30

## Changed
- test: fechar as lacunas de cobertura nomeadas na revisao
- perf: baixar o chunk da secao em paralelo com os gates de scope
- perf: preload das duas faces que o shell pinta na primeira renderizacao
- perf: pre-comprimir assets no build e negociar no handler
- perf: resolver alvo dinamico pelo group-version antes do sweep de discovery
- perf: generalizar o LIST global em escopo para alem de Pods
- docs: identificar o LIST global em escopo como maior custo das telas default
- docs: corrigir C1 com medicao real e reordenar a fila
- docs: registrar baseline de carregamento e plano de otimizacao

## Fixed
- fix: screen load time
- fix: estabilizar a verificacao no Linux
- fix: corrigir vulnerabilidades nas dependencias web
- fix: corrigir quatro regressoes encontradas na revisao dos cinco passos

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.12.0...0.12.1

## [0.12.0] - 2026-10-12

## Added
- feat: refine resource workflows and port forwarding for 0.12

## Changed
- Merge pull request #34 from fvmoraes/V0.12.0

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.11.0...0.12.0

## [0.11.0] - 2026-10-09

## Added
- feat: unify resource workspaces and add dynamic Kubernetes views

## Changed
- Merge pull request #32 from fvmoraes/codex/v0.11.0
- test: align Kind denial checks with live Kubernetes reads

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.10.0...0.11.0

## [Unreleased]

### Added

- Dynamic Resource Views: discover native APIs and CRDs, search
  by name/kind/short name/group, and pin, reorder or remove views per context.
  Lists use Kubernetes printer columns and provide explicit read-only YAML.
- Helm releases backed by Secrets or ConfigMaps, with history, resource links,
  explicit values/manifest reads, values upgrades and revision rollback.
- Gateway API inventories, relationships, details and authorized YAML editing.
- Kubeconfig file/text import or local path registration, and saved context
  colors on subtle shell dividers.
- Optional Pod container count/state dots and quantitative usage bars including
  HPA replica capacity; client load diagnostics in Settings.
- Direct namespace-scope switching from the header, and individual/bulk Event
  acknowledgment with links to built-in or discovered custom objects.
- Background GitHub release checks every two hours and a footer download link.
- Object Actions list active and saved Pod/Service port forwards, with browser
  links, stop, delete and explicit re-enable on the saved local port after restart.
  Starting another connection replaces the previous one for that object.

### Changed

- All inventories fill the available content area; details overlay the bottom
  70% of the window without shrinking the list. Closing restores full access.
- Pods inventory shows only the latest Job execution per CronJob, retaining
  retries/parallel Pods. Jobs retains available history and exact Pod navigation
  stays accessible. Unknown Job history is reported without hiding ambiguous Pods.
- Automatic inventory refresh defaults to enabled at a fixed 5 seconds, with
  one global toggle. Five recent inventory queries remain warm in memory.
- Initial columns follow a compact common order and adapt to narrow viewports.
  User visibility and drag/button ordering preferences persist without expiry.
- Namespace selection starts at the scope default. Explicit All loads the
  default namespace before other authorized origins.
- Only Pods expose bulk deletion; other resource tables retain compatible
  selection/actions without bulk delete.
- Custom Resources has its own sidebar group between Configuration and Storage,
  with Add Custom Resource first and saved views below it.
- Common detail tabs have a consistent order; resource-specific tabs follow
  alphabetically and Actions stays last. YAML keeps syntax colors while editing.
- Table columns keep common fields first, then additional fields alphabetically
  by their displayed labels. Explicit custom orders continue to take precedence.
- Context colors use Blue, Yellow, Red and Green presets and a full-width header
  divider. English is the active language; planned translations show `(future)`.

### Fixed

- Related-resource navigation selects the destination namespace, filters the
  exact inventory item and opens its own details.
- Native YAML editing, including Secrets/ConfigMaps and cluster resources,
  preserves identity, resource version and drafts after conflicts. Data views
  distinguish UTF-8 from Base64 without silently decoding editable values.
- Pod startup/readiness transitions are distinguished from actual failures.
- Read recovery distinguishes RBAC denial from authentication, discovery,
  network and timeout failures, with bounded retries and partial coverage.
- SQLite migration 0004 preserves existing preferences and enables context
  colors, column ordering and custom views across application restarts.
- SQLite migration 0005 preserves existing settings and adds bounded saved
  port-forward recipes, isolated by profile, context and source object.
- Port-forward setup cancellation closes the listener; concurrent replacements
  are serialized per source object and keep the global session limit.
- Successful scope saves clear their inputs. Context switches do not wait for
  auxiliary reads or allow delayed responses to replace newer selections.
- Virtualized tables reuse filter choices and row measurements while scrolling,
  avoiding repeated work across every loaded row.
- macOS DMGs include an Applications shortcut beside the app for drag-and-drop
  installation, verified by the native packaging test.

### Security

- Update the Go build toolchain to 1.26.9 and refresh networking and OCI
  dependencies with available security fixes.
- Use Helm 3.21.4, which removes the legacy containerd dependency, and align
  Kubernetes client modules on 0.36.5.

### Validation scope

- Automated backend, browser and persistence tests use isolated/synthetic
  fixtures. Real-cluster opt-in tests and native macOS/Windows checks remain
  separate validation gates; a local Linux build does not replace them.

## [0.10.0] - 2026-10-07

## Added
- feat: stabilize resource workspace and enable YAML editing

## Changed
- Merge pull request #26 from fvmoraes/fix/pods-authorization-unavailable
- test: wait for Windows updater transaction cleanup
- test: synchronize global resource watch creation
- chore: remove obsolete prototypes and unused frontend code

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.9.0...0.10.0

## [0.9.0] - 2026-10-06

## Added
- feat(ui): unify compact responsive resource views

## Changed
- Merge pull request #25 from fvmoraes/feat/compact-resource-tables

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.8.0...0.9.0

## [0.8.0] - 2026-10-06

## Added
- feat: standardize resource workspace and reorganize repository

## Changed
- Merge pull request #24 from fvmoraes/feat/resource-workspace-ui

## Fixed
- fix(deps): resolve npm and OpenTelemetry audit failures

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.7.0...0.8.0

## [0.7.0] - 2026-09-29

### Added

- Progressive, virtualized resource lists with bounded server-side cursors,
  cancellation, request coalescing, and demand-driven resource watches.
- Resource workspaces with contextual actions, bulk operations, and visible
  RBAC feedback; an explicit default namespace scope is restored per context.
- Problems Engine, workload investigation, aggregated container logs, local
  resource search, and diagnostics without persisting Kubernetes content.

### Changed

- Cache, live snapshots, pages, and cursor payloads share a bounded 224 MiB
  budget; idle resources can be reclaimed and generation changes fence data.
- PartialObjectMetadata, Protobuf, adaptive concurrency, and related prefetch
  are enabled on the measured paths. Compression and streaming lists remain
  opt-in, with JSON/classic LIST fallbacks preserved.
- Desktop startup defers resource work until the shell and required namespace
  scope are ready. Lists preserve useful content during refresh.
- Release validation scans native binaries and nested packages, requires both
  native CI platforms, and preserves reviewed notes across retries. Candidate
  builds use an explicit source commit and consistent native version metadata.

### Fixed

- Empty Pod views and inactive navigation/action controls covered by the final
  UI regression inventory.
- Default-scope activation retries, including expired sessions and defaults
  beyond the first page of saved scopes.
- Retry-After handling, Dashboard prefetch starvation, watch snapshot growth
  and rejected-subscription cleanup.
- Selector matching for missing labels, current and previous OOM diagnostics,
  and cancellation/container selection for aggregated logs.
- Windows npm setup and version propagation to local desktop builds.

### Compatibility

- Secrets remain metadata-only. Resource caches and cursors stay in memory;
  backend authorization, CSRF, generation checks, and loopback bindings remain
  enforced.
- Helm, Gateway API, arbitrary YAML editing, Prometheus integration, and
  simultaneous multi-context operation remain outside this release.

### Download

Installers are available after publication through the
[download guide](https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md).

### Full Changelog

[Changes since the previous official tag](https://github.com/fvmoraes/kubepeep/compare/0.6.1...0.7.0).

## [0.6.2] - 2026-09-08

## Changed
- add: v0.7
- docs(plan): add phased v1 execution plan [skip ci]
- remove file

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.6.1...0.6.2

## [0.6.1] - 2026-09-06

## Changed
- perf(resources): server-side cursor store, origin chunks and over-fetch metrics

## Fixed
- fix: plan adjust

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.6.0...0.6.1

## [0.6.0] - 2026-09-06

## Added
- feat(ux): global namespace filter, resource workspace and bulk actions
- feat(actions): extend workload mutations with restart, delete and cronjob control

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.5.0...0.6.0

## [0.5.0] - 2026-09-05

## Added
- feat(ux): cluster namespace picker and session heal for generation changes

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.4.3...0.5.0

## [0.4.3] - 2026-09-05

## Fixed
- fix(ux): namespace scope save is never stranded on invisible requirements

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.4.2...0.4.3

## [0.4.2] - 2026-09-05

## Fixed
- fix(ux): namespace editor empty-state guidance and correct window title

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.4.1...0.4.2

## [0.4.1] - 2026-09-05

## Fixed
- fix(ux): namespace scope editor usability, palette layering and shell defaults

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.4.0...0.4.1

## [0.4.0] - 2026-09-05

## Added
- feat(release): candidate dry-run mode for reproducible validation (F7/V7-07)
- feat(release): blocking verification gate and prepared 1.0.0 changelog (F7/V7-14, V7-06)
- feat(ux): column visibility on the main resource pages and cluster favorites (F5/V5-06, F6/V6-03)

## Changed
- release: 0.4.0 [skip ci]
- docs(plan): record v1 execution evidence per task ID (F7/V7-01)

## Fixed
- fix(release): match native-runtime matrix check runs in the publish gate (F7/V7-14)

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.3.0...0.4.0

## [0.4.0] - 2026-09-05

## Added
- feat(release): candidate dry-run mode for reproducible validation (F7/V7-07)
- feat(release): blocking verification gate and prepared 1.0.0 changelog (F7/V7-14, V7-06)
- feat(ux): column visibility on the main resource pages and cluster favorites (F5/V5-06, F6/V6-03)

## Changed
- docs(plan): record v1 execution evidence per task ID (F7/V7-01)

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.3.0...0.4.0

## [0.3.0] - 2026-09-05

## Added
- feat(preferences): shell, columns and recent persistence (F6)
- feat(ux): operational experience on the existing framework (F5)
- feat(access): RBAC, CRDs, classes, webhooks, IngressClasses, NetworkPolicies and Endpoints (F4)
- feat(configuration): ReplicaSets kind, quotas, limits, HPA, PDB and ServiceAccounts (F3)
- feat(storage): Cluster and Storage families end to end (F2)
- feat(nodes): cluster-scoped resource contract and Nodes family end to end (F1)
- feat(web): centralized design system, Kubernetes navigation shell and resource framework

## Changed
- build(desktop): fall back to WebKitGTK 4.1 via the webkit2_41 tag (F7/V7-04)
- chore(deps): align apiextensions-apiserver with the Kubernetes v0.35.7 line (F7)
- docs(rbac): cluster-scoped section and new-family checklist from the Nodes slice (V1-10)
- test(e2e): prove bulk namespace paste journey without cluster discovery (U12)
- chore(ci): organize release job names and plan final pipeline improvements
- chore(repo): ignore Wails dependency fingerprint
- chore(repo): close remaining hygiene and documentation gaps
- docs(plan): address multi-namespace loading timeouts
- docs(plan): prioritize restricted access and bulk namespaces
- chore(repo): refine v1 plan and keep generated data private
- chore(repo): v1 execution plan, docs reorganization and repository hygiene

## Fixed
- fix(resources): configurable collection window budget and honest namespace limits

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.2.2...0.3.0

## [0.2.2] - 2026-09-04

## Fixed
- fix(desktop): lowercase wire contract for the Wails bridge

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.2.1...0.2.2

## [0.2.1] - 2026-09-04

## Fixed
- fix(build): application icons derived from the official kubepeep-logo.svg
- fix: adjust svg

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.2.0...0.2.1

## [0.2.0] - 2026-09-04

## Added
- feat(release): publish installers with the version in the filename

## Changed
- release: 0.2.0 [skip ci]

## Fixed
- fix(release): quote versioned allowlist entries and silence SC2086 on intentional globs

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.6...0.2.0

## [0.2.0] - 2026-09-04

## Added
- feat(release): publish installers with the version in the filename

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.6...0.2.0

## [0.1.6] - 2026-09-04

## Fixed
- fix(release): smoke matches the real /releases/download/<tag> redirect route

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.5...0.1.6

## [0.1.5] - 2026-09-04

## Changed
- release: 0.1.5 [skip ci]

## Fixed
- fix(release): declare TAG in the step env of the permanent-URL smoke
- fix(release): require consecutive failed readings before aborting publish

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.4...0.1.5

## [0.1.5] - 2026-09-04

## Fixed
- fix(release): require consecutive failed readings before aborting publish

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.4...0.1.5

## [0.1.4] - 2026-09-04

## Fixed
- fix(serve): respond the SPA index at the root for plain HTTP health probes

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.3...0.1.4

## [0.1.3] - 2026-09-04

## Fixed
- fix(release): retry the permanent-URL smoke while the latest redirect propagates

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.2...0.1.3

## [0.1.2] - 2026-09-04

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): create dist/staging inside container and restore version-out for verify
- fix(release): container stages binary into dist/staging with universal permissions
- fix(release): nfpm diagnostics via error annotations (runner-only failure, invisible without auth)
- fix(release): create dist/ before nfpm and CLI archive steps (no output dir on clean runner)
- fix(release): run Linux version check inside the build container; hdiutil retry; NOTICE in CLI archives
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-04

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): container stages binary into dist/staging with universal permissions
- fix(release): nfpm diagnostics via error annotations (runner-only failure, invisible without auth)
- fix(release): create dist/ before nfpm and CLI archive steps (no output dir on clean runner)
- fix(release): run Linux version check inside the build container; hdiutil retry; NOTICE in CLI archives
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): nfpm diagnostics via error annotations (runner-only failure, invisible without auth)
- fix(release): create dist/ before nfpm and CLI archive steps (no output dir on clean runner)
- fix(release): run Linux version check inside the build container; hdiutil retry; NOTICE in CLI archives
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): create dist/ before nfpm and CLI archive steps (no output dir on clean runner)
- fix(release): run Linux version check inside the build container; hdiutil retry; NOTICE in CLI archives
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): run Linux version check inside the build container; hdiutil retry; NOTICE in CLI archives
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- release: 0.1.2 [skip ci]
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): track build/linux/nfpm.yaml and build/windows/icon.ico (ignored by build/ pattern)
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- release: 0.1.2 [skip ci]
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(release): version-env injection in container build, nfpm config, icon, dependabot
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.2] - 2026-09-03

## Changed
- refactor(release): build in parallel with verify; tag only after all gates

## Fixed
- fix(verify): prune go.sum entries added by 'go mod download all'
- fix(release): unblock container tidy offline and ensure NSIS on Windows

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.1...0.1.2

## [0.1.1] - 2026-09-03

## Changed
- chore(verify): drop retired goreleaser snapshot harness

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/compare/0.1.0...0.1.1

## [0.1.0] - 2026-09-03

## Added
- feat(release): automated desktop release pipeline (Wails, all platforms)
- feat: YAML diff against the kubectl last-applied baseline (F7-02)
- feat: saved favorites with schema-bound persistence and palette group (F7-01)
- feat: global resource search in the command center (F7-04)
- feat: real exec terminal with xterm.js (F7-05)
- feat: observability follow-ups — lifecycle logs, request correlation, error sampler, doctor checks
- feat: phase 5 — observability: numeric durations, optional /metrics endpoint
- feat: phase 4 — architecture guardrails, coverage and timer race fix
- feat: complete phase 3 — dashboard navigation, namespace health and stale indicator
- feat: complete phase 2 — search parser, drawer detail, YAML highlight and logs
- feat: complete phase 1 — migrate all components to design system
- feat: phase 1 design system — tokens, brand SVGs and atomic components
- feat: desktop support and security hardening
- feat: add safe operational shortcuts
- feat: add resource list controls and harden validation
- feat: add secure keyboard command center
- feat: complete kubePeep MVP implementation
- feat: add PermissionsMatrix component and related tests
- feat: initialize kubepeep web application with React, TypeScript, and Vite

## Changed
- license: switch project license to Apache License 2.0
- docs: close G-10 with containerized desktop build, RC artifacts and build guide
- test+docs: E2E coverage for post-MVP features, API docs, drawer click-through fix
- docs: mark F7-02 done — all viable phase 7 items delivered
- docs: record phase 7 progress (F7-01/04/05 done) in the acceptance checklist
- docs: record follow-up execution results in the acceptance checklist
- test: make Playwright E2E serve the production bundle (G-09)
- refactor: consolidate pod classification primitives (F4-02)
- docs: record phase 0-6 execution results in plan
- docs: phase 6 — Compose tests and design system, RBAC, architecture docs
- docs: add comprehensive technical, functional and visual review plan
- docs: update project evidence and local tooling ignores
- docs: record full project reindex
- docs: define secure operational experience
- security: prevent sensitive data in repository history
- Close Phase 3 with native CI evidence
- Honor Windows delete sharing for secure files
- Validate canonical private Windows ACLs
- Expose sanitized Windows CI diagnostics
- Bound remaining native runtime lifecycle tests
- Validate Windows runtime DACL structurally
- Bound native runtime readiness test
- Harden Phase 3 native validation
- Complete Phase 2 specifications
- Add tests for Ginger WebSocket handling and command execution
- docs: adiciona plano de desenvolvimento do Kube Peep

## Fixed
- fix(tests): release fake SPDY mutex before blocking factories
- fix(release): satisfy shellcheck in workflow scripts
- fix: phase 0 critical fixes — flaky tests, context lifecycle and stderr isolation
- fix: harden dashboard rendering and responsive layout
- fix: align restricted Kind validation contracts
- fix: remove Windows installer fixture override
- fix: make Windows installer tests native-safe
- fix: hash Windows update candidates without module autoload
- fix: add safe Windows updater diagnostics
- fix: stabilize native Windows and Kind validation
- fix: stabilize Windows updater and Kind validation
- fix: update artifact.json commit and indexed_at timestamps; add .codebase-memory files to .gitignore

## Security
- security: prevent sensitive data in repository history

## Download

Permanently-updated links: https://github.com/fvmoraes/kubepeep/blob/main/docs/download.md

## Full Changelog
**Full Changelog**: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.0

[0.1.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.0
[0.1.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.1
[0.1.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.2
[0.1.3]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.3
[0.1.4]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.4
[0.1.5]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.5
[0.1.6]: https://github.com/fvmoraes/kubepeep/releases/tag/0.1.6
[0.2.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.2.0
[0.2.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.2.1
[0.2.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.2.2
[0.3.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.3.0
[0.4.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.4.0
[0.4.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.4.1
[0.4.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.4.2
[0.4.3]: https://github.com/fvmoraes/kubepeep/releases/tag/0.4.3
[0.5.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.5.0
[0.6.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.6.0
[0.6.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.6.1
[0.6.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.6.2
[0.8.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.8.0
[0.9.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.9.0
[0.10.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.10.0
[0.11.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.11.0
[0.12.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.12.0
[0.12.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.12.1
[0.13.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.13.0
[0.13.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.13.1
[0.13.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.13.2
[0.14.0]: https://github.com/fvmoraes/kubepeep/releases/tag/0.14.0
[0.14.1]: https://github.com/fvmoraes/kubepeep/releases/tag/0.14.1
[0.14.2]: https://github.com/fvmoraes/kubepeep/releases/tag/0.14.2
