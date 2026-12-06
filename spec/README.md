# Wire contract

| Source | Pinned revision |
| --- | --- |
| [OpenAPI 3 JSON](https://github.com/outline/openapi/blob/3ab480524d24d84d804b2c2d7a7241d84a01cab4/spec3.json) | `3ab480524d24d84d804b2c2d7a7241d84a01cab4` |
| [Outline v1.13.0](https://github.com/outline/outline/tree/f1f5fd364842916af8c4996c75ee3bed3b30aad4) | `f1f5fd364842916af8c4996c75ee3bed3b30aad4` |
| Go model generator | `github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.7.0` |

The JSON file is a byte-for-byte copy of the upstream BSD-3-Clause specification. Its SHA-256 is `b80651c70b8fce3bdc7a6d49c92bf2ae9a9d8667bfea55b12e913e5bc3d79963`. The upstream license is in this directory. The API document's `info.version` is independent of the server release number.

Run `python3 tools/generate.py` from the module root. It applies the tagged-server corrections in memory, generates Go models with oapi-codegen and emits typed methods that share the SDK transport. `python3 tools/generate.py --check` performs a byte comparison. Regeneration requires Python 3 and Go with access to the pinned generator or its populated module cache. Consumers compile the committed Go files. For an offline regeneration with a preinstalled v2.7.0 binary, set `OAPI_CODEGEN` to its path.

## Coverage

The pinned specification has **153 named POST operations**. The SDK also includes `relationships.info` and `relationships.list` from [the tagged relationships handler](https://github.com/outline/outline/blob/v1.13.0/server/routes/api/relationships/relationships.ts). Set exactly one of `documentId` and `reverseDocumentId` for the latter. Opposite documents are filtered by permissions after database pagination. `Operations()` returns a fresh, sorted slice of all 155 names.

A generated request/response pair describes the normal JSON representation used by the SDK. An operation can require a particular role, edition, feature configuration or authentication type. Validation and authorization run on the server. Fields with an unconstrained or extensible schema may be maps. For instance, filter leaf values depend on the field/operator pair. String identifiers remain strings to accommodate documented slugs and UUIDs. Optional nullable fields support omitted, null and value states through `nullable.Nullable[T]`.

## Differences applied to the source contract

| Area | Behavior in the pinned server |
| --- | --- |
| Pagination | Input `limit` and `offset` are integers. Output `PageInfo` also carries `total` and `nextPath` when present. The pagination middleware constructs `nextPath` before fetching data. |
| Documents | The default representation exposes Markdown in `data.text`. Version-specific frontend representations have different envelopes. Revision numbers are integers. The body of `documents.update` accepts a zero or positive `lastRevision`. |
| Revision export and collection import | JSON `revisions.export` returns `data` as a Markdown string. `collections.import` returns `success: true` and schedules a background import without a FileOperation response. |
| Exports and import | Document/revision exports support content negotiation. Nested document export returns a job. The SDK streams file uploads and downloads. `fileOperations.redirect` returns a redirect to a signed URL. |
| Attachments | The presenter includes `id`. Upload creation accepts a client ID and defaults the content type if omitted. File storage may prescribe PUT or multipart POST. |
| Reads and patch operations | `revisions.list` requires a document ID. `revisions.info` can select by document ID, `groups.info` by external ID and `users.info` may select the authenticated user. An omitted group name or share publication flag must survive a partial update. |
| Subscriptions and templates | All three subscription request types and the response use the literal `documents.update`. A published template needs a nonempty ProseMirror document; `ProseMirrorNode` exposes typed nodes, content and marks. Attachments expose the server’s preset values. |
| OAuth clients | Create and update accept the shared `clientType` enum. Info accepts an optional `redirectUri` that the server compares against the registered callback addresses. |
| User invitations | The tag requires an email, name and role for every invite. The optional `UsersInviteRequest.SuppressEmail` controls whether the server sends invitation mail. |
| Response envelopes | The tag returns `data.pins` and `data.documents` for pins, `data.notifications` and `data.unseen` for notifications, `data.shares` for share info, and `data.groupMemberships` for collection group membership operations. `auth.config` lists sign-in providers. |
| Schema composition | The nullable `Comment.resolvedBy` uses a wrapped reference. Shares creation exposes typed mutually exclusive document/collection IDs and the server validates the choice. |

A successful JSON method exposes both its typed envelope and `Response.RawJSON`, including unknown or edition-specific response fields. `Client.Call` decodes directly into a caller-owned type without retaining an extra copy. `subscriptions.info` returns 204 with an empty body when the subscription is absent.

The source of these corrections is the server's [API handler tree](https://github.com/outline/outline/tree/v1.13.0/server/routes/api) and [presenters](https://github.com/outline/outline/tree/v1.13.0/server/presenters). They live in `tools/generate.py` so updating the spec and re-running generation preserves them. Test coverage of generated method dispatch, response examples and live tests measure different properties. Passing the method inventory test verifies the method/path/encoding map. A live check must also exercise suitable permissions, configuration and data.

## v1 public Go contract and live manifest

Both `github.com/AlekseyLobanov/go-outline-api` and its `/raw` import path are
public v1 contracts. Generated request/response fields, optional and nullable
states, method signatures and error behavior are included. A correction to an
upstream wire definition does not permit silently breaking a public Go signature
in a v1 patch release; incompatible pre-v1 corrections belong in the changelog.

[`capabilities.json`](capabilities.json) is a test-only inventory of exactly the
155 names returned by `raw.Operations()`. Each entry records its pinned source,
authorization and configuration requirements, effect, concrete integration
subtests, and any explicit exception. It is not a generated runtime feature
flag table, and it does not claim that a method works merely because it exists.
The autonomous `TestCapabilityManifest` catches inventory drift. Public Go API
availability, deployment capability, wire dispatch, statement coverage and live
semantic verification are separate properties.

The supported current release profile is **persistent-dev-local** against
Outline **v1.13.0**, with explicit owner-approved exceptions:

- Clean local/S3 signed POST/S3 signed PUT jobs are deferred because the Docker
  host is unavailable. Historical runs are not evidence for the current SHA.
- `users.notificationsSubscribe`, `users.notificationsUnsubscribe`,
  `users.resendInvite`, all `oauthClients.*` and `oauthAuthentications.*`:
  mail/OAuth integration tests are outside the current v1 scope, without
  classifying these RPCs as unavailable. No OAuth integration scenario is
  created, including configuration-only client lifecycles.
- `documents.empty_trash`, `collections.export_all`, `auth.delete` require the
  separate disposable profile and are excluded from the current shared
  persistent-workspace release gate. In particular `auth.delete` revokes all
  sessions/API tokens for its identity; it must never target the runner.
- The five `dataAttributes.*` operations and `documents.answerQuestion` have no
  corresponding route in the inspected [public tagged API registry][registry]
  or `server/routes/api` and `plugins` source trees. The local deployment also
  returned the unknown-route control response. Private plugins/editions can
  register additional routes, so this is not a claim about every Outline
  installation. The public raw methods retain their pinned spec contracts.

`documents.insights` is present in the public tagged distribution: the
[handler][insights] checks document access and `insightsEnabled`. A 403 for an
absent document is not an edition test. The live scenario enables insights on
its own document and reads the resulting typed array; aggregation need not
have produced rows for a fresh document.

[registry]: https://github.com/outline/outline/blob/f1f5fd364842916af8c4996c75ee3bed3b30aad4/server/routes/api/index.ts#L87
[insights]: https://github.com/outline/outline/blob/f1f5fd364842916af8c4996c75ee3bed3b30aad4/server/routes/api/documents/documents.ts#L779

The optional `scripts/readiness.py` adapter consumes one `go test -json -count=1`
root-package run and this manifest. It requires the exact tested SDK SHA, server
version/image identifier and storage profile; records spec/manifest/generator
digests; and never copies test Output into the report. An RPC is positive only
when one of its declared scenarios actually ran and passed; any declared
scenario failure dominates success. Skipped and unselected scenarios are
reported distinctly. `--require-complete` additionally requires every mandatory
scenario, all mandatory operations and the root integration/package result to
pass. The adapter does not provide missing credentials, run tests, or turn a
missing event into success. Its partial/skip/failure fixtures run with
`python3 -m unittest discover -s scripts -p 'test_*.py'`.
