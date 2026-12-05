import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
OLD = 'buscatcher:' + 'a' * 40
NEW = 'buscatcher:' + 'b' * 40


class DeploymentTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.path = Path(self.temp.name)
        shutil.copy(ROOT / 'deploy.sh', self.path / 'deploy.sh')
        (self.path / 'bin').mkdir()
        docker = self.path / 'bin/docker'
        docker.write_text('''#!/bin/sh
printf '%s\\n' "$*" >> "$DOCKER_LOG"
if [ "$1" = inspect ]; then
  [ -n "$OLD_IMAGE" ] || exit 1
  printf '%s\\n' "$OLD_IMAGE"
fi
if [ "$1" = cp ]; then
  for dest; do :; done
  printf 'sqlite backup' > "$dest"
fi
''')
        docker.chmod(0o755)
        self.env = dict(os.environ, PATH=str(self.path / 'bin') + ':' + os.environ['PATH'],
                        DOCKER_LOG=str(self.path / 'docker.log'), BUSCATCHER_IMAGE=NEW, OLD_IMAGE=OLD)

    def run_deploy(self):
        return subprocess.run(['sh', 'deploy.sh'], cwd=self.path, env=self.env,
                              capture_output=True, text=True, timeout=5)

    def test_backup_before_replace_and_never_pull_or_build(self):
        result = self.run_deploy()
        self.assertEqual(result.returncode, 0, result.stderr)
        log = (self.path / 'docker.log').read_text()
        self.assertLess(log.index('.backup'), log.index('compose'))
        self.assertIn('--no-build --pull never', log)
        self.assertEqual((self.path / 'releases/previous-image').read_text().strip(), OLD)
        self.assertEqual((self.path / 'releases/current-image').read_text().strip(), NEW)
        self.assertEqual(len(list((self.path / 'releases').glob('*.db'))), 1)

    def test_repeat_does_not_replace_backup(self):
        self.assertEqual(self.run_deploy().returncode, 0)
        self.env['OLD_IMAGE'] = NEW
        self.assertEqual(self.run_deploy().returncode, 0)
        self.assertEqual((self.path / 'releases/previous-image').read_text().strip(), OLD)
        self.assertEqual(len(list((self.path / 'releases').glob('*.db'))), 1)

    def test_different_pending_release_requires_inspection(self):
        (self.path / 'releases').mkdir()
        (self.path / 'releases/pending').write_text('buscatcher:' + 'c' * 40)
        result = self.run_deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn('compose', (self.path / 'docker.log').read_text())

    def test_rejects_mutable_image(self):
        self.env['BUSCATCHER_IMAGE'] = 'buscatcher:latest'
        self.assertNotEqual(self.run_deploy().returncode, 0)
        self.assertFalse((self.path / 'docker.log').exists())

@unittest.skipUnless(shutil.which('docker') or shutil.which('docker-compose'), 'Docker CLI is needed to render Compose; no daemon is required')
class ComposePortsTest(unittest.TestCase):
    def config(self, filename):
        import json
        env = dict(os.environ, BUSCATCHER_IMAGE=NEW, VAPID_PUBLIC_KEY='test',
                   VAPID_PRIVATE_KEY='test', VAPID_CONTACT='mailto:test@example.com')
        command = ['docker-compose'] if shutil.which('docker-compose') else ['docker', 'compose']
        result = subprocess.run(command + ['--env-file', '/dev/null', '-f', filename,
                                 'config', '--format', 'json'], cwd=ROOT, env=env, capture_output=True,
                                text=True, timeout=15, check=True)
        return json.loads(result.stdout)['services']['app']

    def test_production_has_no_published_ports_or_host_network(self):
        service = self.config('docker-compose.prod.yml')
        self.assertFalse(service.get('ports'))
        self.assertNotEqual(service.get('network_mode'), 'host')
        self.assertFalse(service.get('privileged', False))

    def test_development_only_publishes_to_loopback(self):
        ports = self.config('docker-compose.yml')['ports']
        self.assertEqual(len(ports), 1)
        self.assertEqual(ports[0]['host_ip'], '127.0.0.1')
        self.assertEqual(str(ports[0]['published']), '3001')


if __name__ == '__main__':
    unittest.main()
