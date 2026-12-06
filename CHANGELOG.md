# Changelog

## v1.1.0 — 2026-12-06

- API requests automatically receive UUIDv7 Session-Id, X-Request-Id and Trace-Id
  headers, with explicit context/client overrides and resolved hook metadata.
  The existing public RequestEvent layout and v1 signatures are unchanged.
- Optional `resilience` controllers independently enable logical in-flight,
  global/per-RPC rate, 429 cooldown and circuit breaker policies. All are disabled
  by default; immutable copied configuration controls thresholds and wait budgets.
  No retries, execution timeout, physical RPS guarantee or shared global state.
- Request bodies are closed by the layer refusing delegation; response body
  lifetime owns in-flight slots, while half-open probes complete at Do return.
  Storage controllers use a separate fixed group without adding SDK ID headers.
- Runnable autonomous resilience example, escaped IDs in hook logs, and SDK
  Makefile targets backed by the existing full standalone verification script.

## v1.0.0 — 2026-12-06

First stable Go release targeting Outline v1.13.0. Both the root module and `/raw`
import paths are public contracts; there is no `/v1` module suffix.

- Typed raw bindings for 153 pinned OpenAPI operations plus two document
  relationship operations, with a Markdown facade for identity, collections,
  documents, pagination, revision-guarded edits and streamed attachments.
- Append, prepend and first-match patch require `IfRevision`; legacy replacement
  remains unconditional when no revision option is supplied. Writes make one
  attempt. Applications reconcile conflicts and unknown write outcomes.
- Reader/Writer file transfers, signed PUT and multipart POST support, export
  streams with caller-owned bodies, explicit nullable states and structured
  errors compatible with `errors.Is` and `errors.As`.
- Standalone opt-in read-only and owned-fixture write integration tests, a
  155-operation capability manifest, and reporting from actual Go JSON events.
  The current persistent local profile requires 135 positive contracts and
  declares 20 explicit exceptions. Clean local/S3 jobs and mail/OAuth integration
  tests are deferred; see the README for the exact release scope.
- Runnable `examples/hello`, `examples/hooks` and `examples/attachments`, alongside
  compilable Go documentation examples. Autonomous CI checks Go 1.24 and the
  current toolchain, race tests, full and handwritten package coverage ≥70%,
  dependency tidiness and generation reproducibility.

### Incompatible corrections made before v1

The initial generated models were reconciled with the pinned server before
stabilizing the public API. Notably, JSON `RevisionsExportResponse.Data` is a
`*string`, and `CollectionsImportResponse.Success` is a `*bool`; collection import
acknowledges background work rather than returning a FileOperation. Other tagged
server corrections to request fields, nullable states and response envelopes are
listed in [spec/README.md](spec/README.md#differences-applied-to-the-source-contract).

After v1, correcting a known wire definition does not permit silently changing a
public Go signature in a patch release. Add compatible APIs or plan a major
version for incompatible changes. Server Markdown normalization, pagination
without snapshots and ambiguous write results remain explicit limitations.
