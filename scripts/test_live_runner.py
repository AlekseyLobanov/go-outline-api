"""Runner checks must reject missing live storage traffic and avoid copying secrets."""
import importlib.util
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest

RUNNER = Path(__file__).resolve().parents[1] / 'integration/run.py'


def load_runner():
    spec = importlib.util.spec_from_file_location('live_runner', RUNNER)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class LiveRunnerTest(unittest.TestCase):
    def test_s3_evidence_requires_the_requested_signed_upload_mode(self):
        runner = load_runner()
        # Gateway filenames can contain spaces. Never expose the signed URL.
        put = 'owner outline [date offset] ip requester request s3_PutObject file name http://store/key?X-Amz-Signature=secret 200 -\n'
        post = 'owner outline [date offset] ip requester request s3_PostObject file name /outline 200 -\n'
        self.assertEqual(runner.storage_evidence('s3-put', put)['signed_put_uploads'], 1)
        self.assertEqual(runner.storage_evidence('s3-post', post)['post_uploads'], 1)
        for profile, text in [('s3-put', ''), ('s3-put', post), ('s3-post', put)]:
            with self.subTest(profile=profile, text=text):
                with self.assertRaises(RuntimeError):
                    runner.storage_evidence(profile, text)
        self.assertNotIn('secret', str(runner.storage_evidence('s3-put', put)))

    def test_source_archive_includes_working_go_changes_but_excludes_credentials(self):
        runner = load_runner()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'repo'
            root.mkdir()
            subprocess.run(['git', 'init', '-q', str(root)], check=True)
            for name in ['go.mod', 'client.go', 'pending_test.go', '.env', 'token.txt']:
                (root / name).write_text('local working tree content')
            subprocess.run(['git', '-C', str(root), 'add', 'go.mod', 'client.go'], check=True)
            (root / 'client.go').write_text('changed Go source')
            archive = Path(tmp) / 'source.tar'
            runner.source_archive(root, archive)
            with tarfile.open(archive) as tar:
                self.assertEqual(set(tar.getnames()), {'go.mod', 'client.go', 'pending_test.go'})
                self.assertEqual(tar.extractfile('client.go').read(), b'changed Go source')


if __name__ == '__main__':
    unittest.main()
