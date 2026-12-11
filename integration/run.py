#!/usr/bin/env python3
"""Run the live Go suite against fresh, owned Docker installations of Outline."""
import argparse
from collections import Counter
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import secrets
import signal
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
PROFILES = ('clean-local', 's3-post', 's3-put')
IMAGES = {
    'outline': 'outlinewiki/outline:1.13.0',
    'postgres': 'postgres:17-bookworm',
    'redis': 'redis:7.4-alpine',
    'storage': 'ghcr.io/versity/versitygw:v1.11.0',
    'go': 'golang:1.27.1-trixie',
}


def docker(*args, **kwargs):
    result = subprocess.run(['docker', *args], capture_output=True, text=True,
                            timeout=kwargs.pop('timeout', 120), **kwargs)
    if result.returncode:
        # Bootstrap and access-log commands must not echo secret-bearing output.
        detail = '' if args[0] == 'exec' else ': ' + result.stderr.strip()
        raise RuntimeError(f'docker {args[0]} failed (exit {result.returncode}){detail}')
    return result.stdout.strip()


def source_archive(root, destination):
    names = subprocess.check_output(
        ['git', '-C', str(root), 'ls-files', '-z', '--cached', '--others', '--exclude-standard'],
    ).decode().split('\0')
    with tarfile.open(destination, 'w') as archive:
        for name in sorted(set(names)):
            if not name or not (name.endswith('.go') or name in ('go.mod', 'go.sum')
                                or 'testdata' in Path(name).parts or name.startswith('spec/')):
                continue
            path = root / name
            if path.is_file() and not path.is_symlink():
                archive.add(path, arcname=name, recursive=False)


def storage_evidence(profile, text):
    counts = Counter()
    signed_put = 0
    for line in text.splitlines():
        fields = line.split(maxsplit=8)
        if len(fields) > 7 and fields[7].startswith('s3_'):
            operation = fields[7]
            counts[operation] += 1
            signed_put += operation == 's3_PutObject' and 'x-amz-signature=' in line.lower()
    post = counts['s3_PostObject']
    if (profile == 's3-post' and not post) or (profile == 's3-put' and (not signed_put or post)):
        raise RuntimeError(f'{profile}: expected signed upload traffic was not observed')
    return {'operations': dict(counts), 'post_uploads': post, 'signed_put_uploads': signed_put}


def cleanup(label):
    errors = []
    for query, remove in [(('ps', '-aq'), ('rm', '-fv')),
                          (('network', 'ls', '-q'), ('network', 'rm'))]:
        try:
            ids = docker(*query, '--filter', 'label=' + label).split()
            if ids:
                docker(*remove, *ids)
        except (RuntimeError, subprocess.TimeoutExpired) as exc:
            errors.append(str(exc))
    if errors:
        raise RuntimeError('Docker cleanup failed; remove resources with label ' + label)


def wait_ready(container, *command):
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        if docker('inspect', '--format', '{{.State.Running}}', container) != 'true':
            raise RuntimeError(f'{container} exited before becoming ready')
        try:
            docker('exec', container, *command, timeout=10)
            return
        except (RuntimeError, subprocess.TimeoutExpired):
            time.sleep(1)
    raise RuntimeError(f'{container} did not become ready within 180 seconds')


def env_file(path, values):
    path.touch(mode=0o600)
    path.write_text(''.join(f'{key}={value}\n' for key, value in values.items()))
    return str(path)


def run_profile(profile, output, images, archive, revision, dirty):
    name = 'outline-live-' + uuid.uuid4().hex[:12]
    label = 'go-outline-api.integration=' + name
    output.mkdir()
    image_info = {key: json.loads(docker('image', 'inspect', image))[0]
                  for key, image in images.items() if key != 'storage' or profile != 'clean-local'}
    image_ids = {key: value['Id'] for key, value in image_info.items()}
    print(f'{profile}: provisioning fresh Outline v1.13.0 ({name})', flush=True)
    try:
        with tempfile.TemporaryDirectory(prefix='outline-live-') as tmp:
            tmp = Path(tmp)
            docker('network', 'create', '--label', label, name)

            def start(service, image, *args):
                return docker('run', '-d', '--name', name + '-' + service,
                              '--label', label, '--network', name, '--network-alias', service,
                              *args, image)

            password = secrets.token_hex(24)
            start('pg', image_ids['postgres'], '--env-file', env_file(tmp / 'pg.env', {
                'POSTGRES_USER': 'outline', 'POSTGRES_DB': 'outline', 'POSTGRES_PASSWORD': password,
            }))
            start('redis', image_ids['redis'])
            wait_ready(name + '-pg', 'pg_isready', '-h', '127.0.0.1', '-U', 'outline', '-d', 'outline')
            env = {
                'NODE_ENV': 'production', 'URL': 'http://outline:3000', 'PORT': '3000',
                'SECRET_KEY': secrets.token_hex(32), 'UTILS_SECRET': secrets.token_hex(32),
                'DATABASE_URL': f'postgres://outline:{password}@pg:5432/outline',
                'PGSSLMODE': 'disable', 'REDIS_URL': 'redis://redis:6379',
                'FORCE_HTTPS': 'false', 'FILE_STORAGE': 'local',
                'FILE_STORAGE_LOCAL_ROOT_DIR': '/tmp/outline-storage',
                'LOG_LEVEL': 'error', 'ENABLE_UPDATES': 'false', 'WEB_CONCURRENCY': '1',
            }
            if profile != 'clean-local':
                access, secret = secrets.token_hex(10), secrets.token_hex(24)
                storage_env = env_file(tmp / 'storage.env', {
                    'ROOT_ACCESS_KEY_ID': access, 'ROOT_SECRET_ACCESS_KEY': secret,
                    'VGW_PORT': ':9000', 'VGW_ACCESS_LOG': '/tmp/access.log',
                })
                docker('run', '-d', '--name', name + '-store', '--label', label,
                       '--network', name, '--network-alias', 'store', '--env-file', storage_env,
                       '--entrypoint', 'sh', image_ids['storage'], '-c',
                       'mkdir -p /buckets/outline && exec /usr/local/bin/versitygw posix /buckets')
                env.update({
                    'FILE_STORAGE': 's3', 'AWS_ACCESS_KEY_ID': access, 'AWS_SECRET_ACCESS_KEY': secret,
                    'AWS_REGION': 'us-east-1', 'AWS_S3_UPLOAD_BUCKET_URL': 'http://store:9000',
                    'AWS_S3_UPLOAD_BUCKET_NAME': 'outline', 'AWS_S3_FORCE_PATH_STYLE': 'true',
                    'AWS_S3_ACL': 'private', 'AWS_S3_UPLOAD_METHOD': profile[3:],
                })
            start('outline', image_ids['outline'], '--env-file', env_file(tmp / 'outline.env', env))
            wait_ready(name + '-outline', 'node', '-e',
                       'fetch("http://localhost:3000/_health").then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))')
            docker('cp', str(ROOT / 'integration/seed.cjs'), name + '-outline:/tmp/seed.cjs')
            docker('exec', name + '-outline', 'node', '/tmp/seed.cjs')
            docker('cp', name + '-outline:/tmp/live.env', str(tmp / 'live.env'))

            # Copy an archive, not a bind mount: the Docker daemon may be remote.
            docker('create', '--name', name + '-test', '--label', label, '--network', name,
                   '--env-file', str(tmp / 'live.env'), '--workdir', '/workspace',
                   '--entrypoint', 'sh', image_ids['go'], '-c',
                   'tar xf /tmp/source.tar -C /workspace && '
                   "go test -mod=readonly -count=1 -race -json -timeout=8m -run '^TestIntegration$' .")
            docker('cp', str(archive), name + '-test:/tmp/source.tar')
            print(f'{profile}: running live read/write scenarios', flush=True)
            with (output / 'events.json').open('w') as events, (output / 'build.log').open('w') as build:
                result = subprocess.run(['docker', 'start', '-a', name + '-test'],
                                        stdout=events, stderr=build, timeout=900)
            exit_code = docker('inspect', '--format', '{{.State.ExitCode}}', name + '-test')
            metadata = {
                'source_commit': revision, 'working_tree_dirty': dirty,
                'source_archive_sha256': hashlib.sha256(archive.read_bytes()).hexdigest(),
                'images': {key: {'reference': images[key], 'id': value['Id'],
                                 'digests': value.get('RepoDigests', [])} for key, value in image_info.items()},
            }
            (output / 'provisioning.json').write_text(json.dumps(metadata, indent=2) + '\n')
            readiness = subprocess.run([
                sys.executable, str(ROOT / 'scripts/readiness.py'), str(output / 'events.json'),
                '--sdk-sha', revision, '--outline-version', '1.13.0',
                '--outline-image', image_info['outline']['Id'], '--storage-profile', profile,
                '--output', str(output / 'readiness.json'), '--require-complete',
            ], check=False)
            if result.returncode or exit_code != '0' or readiness.returncode:
                raise RuntimeError(f'{profile}: live tests failed; see {output}')
            if profile != 'clean-local':
                # Store only operation counts, never access keys or signed URLs.
                text = docker('exec', name + '-store', 'cat', '/tmp/access.log')
                evidence = storage_evidence(profile, text)
                (output / 'storage.json').write_text(json.dumps(evidence, indent=2) + '\n')
            print(f'{profile}: passed with complete readiness', flush=True)
    finally:
        cleanup(label)
        print(f'{profile}: temporary Docker resources removed', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--profile', choices=('all', *PROFILES), default='all')
    parser.add_argument('--output', type=Path, help='New results directory; must not already exist')
    parser.add_argument('--go-image', default=IMAGES['go'], help='Go image with a C compiler for race tests')
    args = parser.parse_args()
    stamp = datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%SZ') + '-' + uuid.uuid4().hex[:8]
    output = (args.output or ROOT / 'integration-results' / stamp).resolve()
    images = dict(IMAGES, go=args.go_image)
    profiles = PROFILES if args.profile == 'all' else (args.profile,)
    revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=ROOT, text=True).strip()
    dirty = bool(subprocess.check_output(['git', 'status', '--porcelain'], cwd=ROOT, text=True).strip())
    docker('info')
    for key, image in images.items():
        if key == 'storage' and profiles == ('clean-local',):
            continue
        probe = subprocess.run(['docker', 'image', 'inspect', image], capture_output=True, timeout=30)
        if probe.returncode:
            print('Pulling ' + image, flush=True)
            docker('pull', image, timeout=600)
    output.mkdir(parents=True, exist_ok=False)
    print('Results: ' + str(output), flush=True)
    with tempfile.TemporaryDirectory(prefix='outline-source-') as tmp:
        archive = Path(tmp) / 'source.tar'
        source_archive(ROOT, archive)
        for profile in profiles:
            run_profile(profile, output / profile, images, archive, revision, dirty)


def interrupt(*_):
    # KeyboardInterrupt also breaks out of subprocess.run without waiting for
    # its child to finish; cleanup then stops the owned containers.
    raise KeyboardInterrupt


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, interrupt)
    try:
        main()
    except (RuntimeError, OSError, subprocess.SubprocessError) as exc:
        print(str(exc), file=sys.stderr)
        sys.exit(1)
    except KeyboardInterrupt:
        sys.exit(130)
