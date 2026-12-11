# Fresh Outline integration runs

From the repository root, run all three profiles:

```sh
make integration
```

Requirements: Python 3.9+, Git, a Docker CLI and access to a Linux Docker Engine.
No host Go, Node.js, Docker Compose, production Outline installation or stored
credentials are needed. Image pulls and Go module downloads require internet
access on the Docker host. The selected Docker context is honored, including
SSH contexts; the runner copies source files instead of bind-mounting host paths.
Docker Desktop with Linux containers can also be used. The pinned Go image
includes the C compiler required for `-race`.

To run one profile or choose a results directory:

```sh
python3 integration/run.py --profile clean-local
python3 integration/run.py --profile s3-post
python3 integration/run.py --profile s3-put --output integration-results/my-put-run
```

`--profile all` is the default. `--output` must name a new directory; prior
results are never overwritten. `--go-image` can select another Go 1.24+ Linux
image with a C compiler if needed. Service images are selected in `run.py`, including the supported Outline
version and tested storage implementation. Resolved image IDs are recorded for
each run.

Each profile gets a new network, PostgreSQL data directory, Redis instance,
Outline v1.13.0 installation and storage. The S3 profiles use Versity Gateway
v1.11.0 with a fresh bucket; they test S3-compatible signed uploads, not an
AWS-hosted bucket. No ports are published. Existing instances, volumes and
credentials are not used. Unique Docker labels limit cleanup to resources
created by that profile. Containers, anonymous volumes and networks are removed
on success, failure, Ctrl-C or SIGTERM. A force kill, Docker disconnection or
host crash can prevent cleanup; use the label printed in the error to inspect
and remove that run's resources.

The bootstrap refuses a nonempty Outline installation. It creates a dedicated
administrator and member, their API keys, an APP session and an immutable read
fixture with a saved revision. It uses Outline's own models; external sign-in,
mail and OAuth are outside these tests. Credentials exist only in the temporary
containers and private temporary files, which are deleted after the run. The
runner ignores inherited `OUTLINE_*` and integration opt-in variables.

The existing `TestIntegration` runs with reads, writes and disposable-workspace
export enabled, with race detection and no Go test cache. It verifies document
and collection lifecycles, revision conflicts, attachment bytes, archive contents,
asynchronous imports/exports and identity/permission scenarios. Readiness must
be complete; skipped or missing mandatory scenarios fail the run. S3 access logs
must additionally show the requested POST or presigned PUT upload mode. For storage access logs, only operation counts are retained; the raw access
logs with signed URLs and access keys are discarded.

Results are written under `integration-results/<run>/<profile>/`:

- `events.json`: actual `go test -json` events, including failures.
- `build.log`: compiler/module-download diagnostics.
- `readiness.json`: the existing manifest-based completeness report.
- `provisioning.json`: source commit, dirty-tree flag, source archive hash and
  actual image IDs/digests. Working Go changes are copied and tested, so a dirty
  run is explicitly identified rather than attributed to a clean commit.
- `storage.json`: S3 operation counts and signed upload evidence, for S3 profiles.

The manual **Fresh Outline integration** GitHub Actions workflow runs the same
runner in a three-profile matrix and uploads these results even after a test
failure. It needs no repository secrets. Ordinary autonomous checks remain
separate and do not start Docker or contact Outline.
