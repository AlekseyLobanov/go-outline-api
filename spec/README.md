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
