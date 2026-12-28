import importlib.util
import json
import os
from pathlib import Path
import plistlib
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / 'scripts/persona_identity.py'
GIT = shutil.which('git')
spec = importlib.util.spec_from_file_location('runtime_identity_under_test', SCRIPT)
identity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(identity)


def environment(home, **extra):
    return {'HOME': str(home), 'PATH': os.environ['PATH'], 'PYTHONDONTWRITEBYTECODE': '1', **extra}


def executable(path, text):
    path.write_text(text)
    path.chmod(0o755)


FORMER_NAME = 'jar' + 'vis'
FORMER_PREFIX = FORMER_NAME.upper() + '_'


class PersonaScriptIdentityTests(unittest.TestCase):
    def test_environment_uses_only_the_current_prefix_including_explicit_empty(self):
        for values, expected in (({}, ''), ({FORMER_PREFIX + 'HOME': 'old'}, 'old'),
                                 ({'PERSONA_HOME': 'new', FORMER_PREFIX + 'HOME': 'old'}, 'new'),
                                 ({'PERSONA_HOME': '', FORMER_PREFIX + 'HOME': 'old'}, '')):
            self.assertEqual(identity.env_value('PERSONA_HOME', values), expected)
        self.assertEqual(identity.env_value('PERSONA_PERSONA_ID', {'PERSONA_PERSONA_ID': 'correct', 'PERSONA_ID': 'wrong'}), 'correct')

    def test_lexical_custom_roots_do_not_create_default_aliases(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            for value, expected in (('~', home), ('~/state with spaces', home / 'state with spaces'),
                                    ('one/../two', home / 'two'), ('/tmp/a/../b', Path('/tmp/b'))):
                self.assertEqual(identity.data_dir(home, {'PERSONA_HOME': value}), str(expected))
            custom = home / 'profile with $ " \\ % characters'
            self.assertEqual(identity.prepare_dir(home, {'PERSONA_HOME': str(custom), FORMER_PREFIX + 'HOME': 'ignored'}), str(custom))
            self.assertFalse((home / '.persona').exists())
            self.assertFalse(os.path.lexists(home / ('.' + FORMER_NAME)))
            (home / 'hop').symlink_to(custom, target_is_directory=True)
            self.assertEqual(identity.data_dir(home, {'PERSONA_HOME': 'hop/../second'}), str(home / 'second'))

    def test_default_query_is_pure_and_initialization_preserves_one_store(self):
        for initial in ('fresh', 'former', 'current', 'independent'):
            with self.subTest(initial=initial), tempfile.TemporaryDirectory() as directory:
                home = Path(directory)
                former, current = home / ('.' + FORMER_NAME), home / '.persona'
                if initial in ('former', 'independent'):
                    former.mkdir()
                    (former / 'old.fixture').write_text('old-data')
                if initial in ('current', 'independent'):
                    current.mkdir()
                    (current / 'new.fixture').write_text('new-data')
                before = sorted(p.name for p in home.iterdir())
                if initial == 'independent':
                    with self.assertRaisesRegex(OSError, 'independent'):
                        identity.prepare_dir(home, {})
                    self.assertEqual(sorted(p.name for p in home.iterdir()), before)
                    self.assertFalse(os.path.samefile(former, current))
                    continue
                expected = former if initial == 'former' else current
                self.assertEqual(identity.data_dir(home, {}), str(expected))
                self.assertEqual(sorted(p.name for p in home.iterdir()), before)
                identity.prepare_dir(home, {})
                identity.prepare_dir(home, {})
                if initial == 'former':
                    # a former-name store gets the current name as an alias (#1445)
                    self.assertTrue(os.path.samefile(former, current))
                    self.assertEqual((current / 'old.fixture').read_text(), 'old-data')
                else:
                    # a current-name store gets no former-name alias (#1445)
                    self.assertFalse(os.path.lexists(former))
                    self.assertEqual(sorted(p.name for p in home.iterdir()), ['.persona'])

    def test_dangling_canonical_root_is_not_repaired(self):
        for target in ('./missing', './.persona/.'):
            with self.subTest(target=target), tempfile.TemporaryDirectory() as directory:
                home = Path(directory)
                current = home / '.persona'
                current.symlink_to(target, target_is_directory=True)
                with self.assertRaisesRegex(OSError, 'unavailable'):
                    identity.prepare_dir(home, {})
                self.assertEqual(os.readlink(current), target)
                self.assertFalse(os.path.lexists(home / ('.' + FORMER_NAME)))
                self.assertFalse((home / 'missing').exists())

    def test_external_dangling_cycles_and_symlink_parent_escape_are_rejected(self):
        for kind in ('external', 'cycle', 'parent-escape', 'custom'):
            with self.subTest(kind=kind), tempfile.TemporaryDirectory() as directory:
                home = Path(directory) / 'home'
                home.mkdir()
                external = Path(directory) / 'external'
                external.mkdir()
                env = {}
                if kind == 'external':
                    (home / '.persona').symlink_to(external / 'missing')
                elif kind == 'cycle':
                    (home / '.persona').symlink_to('.persona')
                elif kind == 'parent-escape':
                    (external / 'nested').mkdir()
                    (home / 'hop').symlink_to(external / 'nested')
                    (home / '.persona').symlink_to('hop/../.persona')
                else:
                    (home / 'custom').symlink_to(external / 'missing')
                    env['PERSONA_HOME'] = str(home / 'custom')
                with self.assertRaises(OSError):
                    identity.prepare_dir(home, env)
                self.assertFalse((external / 'missing').exists())
                self.assertFalse((external / '.persona').exists())

    def test_former_name_alias_only_for_a_former_name_store(self):
        # #1445: a current-name store gets no alias under the former name, and one an operator left (or removed)
        # stays as it is; a former-name store gets the current name as an alias to the same store
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            former = home / ('.' + FORMER_NAME)
            identity.prepare_dir(home, {})
            identity.prepare_dir(home, {})
            self.assertFalse(os.path.lexists(former))
            former.symlink_to('.persona')
            identity.prepare_dir(home, {})
            self.assertEqual(os.readlink(former), '.persona')
            former.unlink()
            identity.prepare_dir(home, {})
            self.assertFalse(os.path.lexists(former))
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            former = home / ('.' + FORMER_NAME)
            former.mkdir()
            identity.prepare_dir(home, {})
            self.assertEqual(os.readlink(home / '.persona'), '.' + FORMER_NAME)
            self.assertTrue(os.path.samefile(home / '.persona', former))

    def test_service_root_survives_an_ssh_environment_without_prefixes(self):
        for name in ('personad.service', 'personad-node.service', 'persona-link.service'):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as directory:
                home = Path(directory)
                root = str(home / 'profile with $ " \\ %h chars')
                unit = home / '.config/systemd/user' / name
                unit.parent.mkdir(parents=True)
                quote = lambda value: '"' + value.replace('\\', '\\\\').replace('"', '\\"').replace('%', '%%') + '"'
                unit.write_text('[Service]\nEnvironment=' + quote('PERSONA_HOME=ignored') + '\nEnvironment=' + quote('PERSONA_HOME=' + root) + '\n')
                self.assertEqual(identity.data_dir(home, identity.service_environment(home, {})), root)
                self.assertEqual(identity.service_environment(home, {'PERSONA_HOME': '', FORMER_PREFIX + 'HOME': 'explicit'}), {'PERSONA_HOME': '', FORMER_PREFIX + 'HOME': 'explicit'})
                unit.write_text('[Service]\nEnvironment="PERSONA_HOME=%h/profile"\n')
                self.assertEqual(identity.data_dir(home, identity.service_environment(home, {})), str(home / 'profile'))

    def test_role_selection_never_borrows_the_colocated_hubs_root(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            units = home / '.config/systemd/user'; units.mkdir(parents=True)
            for name, role in [('personad.service', 'hub'), ('personad-node.service', 'node'), ('persona-link.service', 'link')]:
                (units / name).write_text('[Service]\nEnvironment="PERSONA_HOME=' + str(home / role) + '"\n')
            for role in ('hub', 'node', 'link'):
                self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, role)), str(home / role))
            with self.assertRaisesRegex(OSError, 'different state roots'):
                identity.service_environment(home, {})
            binary = home / 'link/bin/persona-link'; binary.parent.mkdir(parents=True)
            executable(binary, '#!/bin/sh\nprintf "%s" "$PERSONA_HOME"\n')
            result = subprocess.run(['bash', str(ROOT / 'scripts/deploy/link-systemd.sh'), 'status'], env=environment(home), capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout, str(home / 'link'))

    def test_current_unit_without_environment_keeps_its_default_root(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            current = home / '.persona'; current.mkdir()
            units = home / '.config/systemd/user'; units.mkdir(parents=True)
            (units / 'personad-node.service').write_text('[Service]\nExecStart=%h/.persona/bin/personad node --attach\n')
            (units / 'persona-link.service').write_text('[Service]\nEnvironment="PERSONA_HOME=other-link"\n')
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'node')), str(current))
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'link')), str(home / 'other-link'))

    def test_former_service_definitions_fail_closed_on_missing_required_inputs(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            units = home / '.config/systemd/user'
            units.mkdir(parents=True)
            for suffix in ('d.service', 'd-node.service', '-link.service'):
                (units / (FORMER_NAME + suffix)).write_text('[Service]\nEnvironmentFile=/unread/former.env\n')
            for role in ('auto', 'hub', 'node', 'link'):
                with self.assertRaises(FileNotFoundError):
                    identity.service_environment(home, {}, role)
            (units / (FORMER_NAME + 'd.service')).write_text('[Service]\nEnvironment="' + FORMER_PREFIX + 'HOME=old-profile"\n')
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'hub')), str(home / 'old-profile'))
            self.assertFalse((home / 'old-profile').exists())

    def test_launchd_services_choose_the_matching_role(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            agents = home / 'Library/LaunchAgents'; agents.mkdir(parents=True)
            for role in ('node', 'link'):
                (agents / ('com.persona.' + role + '.plist')).write_bytes(plistlib.dumps({'EnvironmentVariables': {'PERSONA_HOME': role + '-profile'}}))
            for role in ('node', 'link'):
                self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, role)), str(home / (role + '-profile')))

    def test_services_with_the_same_canonical_root_are_not_ambiguous(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            identity.prepare_dir(home, {})
            units = home / '.config/systemd/user'; units.mkdir(parents=True)
            (units / 'personad.service').write_text('[Service]\nEnvironment="PERSONA_HOME=' + str(home / '.persona') + '"\n')
            (units / 'personad-node.service').write_text('[Service]\nEnvironment="PERSONA_HOME=' + str(home / '.persona') + '"\n')
            self.assertTrue(os.path.samefile(identity.data_dir(home, identity.service_environment(home, {})), home / '.persona'))

    def test_unit_resets_and_ordered_dropins_match_the_effective_root(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            unit = home / '.config/systemd/user/personad.service'; unit.parent.mkdir(parents=True)
            unit.write_text('[Service]\nEnvironment="PERSONA_HOME=old"\nEnvironment=\nEnvironment="PERSONA_HOME=after-reset"\n')
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'hub')), str(home / 'after-reset'))
            dropins = unit.with_name(unit.name + '.d'); dropins.mkdir()
            (dropins / '10-root.conf').write_text('[Service]\nEnvironment="PERSONA_HOME=first"\n')
            (dropins / '20-root.conf').write_text('[Service]\nEnvironment="PERSONA_HOME=last"\n')
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'hub')), str(home / 'last'))
            (dropins / '30-empty.conf').write_text('[Service]\nEnvironment="PERSONA_HOME="\n')
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {}, 'hub')), str(home / '.persona'))
            (dropins / '40-external.conf').write_text('[Service]\nEnvironmentFile=/unread/fixture.env\n')
            with self.assertRaisesRegex(FileNotFoundError, 'unavailable'):
                identity.service_environment(home, {}, 'hub')

    def test_hub_unit_writer_and_reader_agree_with_xdg_config_home(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            commands = home / 'commands'; commands.mkdir()
            executable(commands / 'systemctl', '#!/bin/sh\n[ -f "$XDG_CONFIG_HOME/systemd/user/personad.service" ] || exit 4\n')
            config = home / 'xdg config'
            root = home / 'hub profile'
            env = environment(home, PERSONA_HOME=str(root), XDG_CONFIG_HOME=str(config))
            env['PATH'] = str(commands) + ':' + env['PATH']
            result = subprocess.run(['bash', str(ROOT / 'scripts/deploy/hub-systemd.sh')], env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertFalse((home / '.config').exists())
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {'XDG_CONFIG_HOME': str(config)}, 'hub')), str(root))

    def test_xdg_service_and_launchd_environment_are_read_without_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            config = home / 'alternate config'
            unit = config / 'systemd/user/persona-link.service'
            unit.parent.mkdir(parents=True)
            unit.write_text('[Service]\nEnvironment="PERSONA_HOME=profile"\n')
            values = identity.service_environment(home, {'XDG_CONFIG_HOME': str(config)})
            self.assertEqual(identity.data_dir(home, values), str(home / 'profile'))
            plist = home / 'Library/LaunchAgents/com.persona.node.plist'
            plist.parent.mkdir(parents=True)
            plist.write_bytes(plistlib.dumps({'EnvironmentVariables': {'PERSONA_HOME': str(home / 'Mac profile')}}))
            self.assertEqual(identity.data_dir(home, identity.service_environment(home, {})), str(home / 'Mac profile'))

    def test_embedded_remote_resolver_preserves_binary_stdin_and_uses_remote_home(self):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            local, remote = base / 'local', base / 'remote'
            local.mkdir(); remote.mkdir()
            root = remote / 'custom remote'
            unit = remote / '.config/systemd/user/personad.service'
            unit.parent.mkdir(parents=True)
            unit.write_text('[Service]\nEnvironment="PERSONA_HOME=' + str(root) + '"\n')
            result = subprocess.run([sys.executable, str(SCRIPT), '--prepare', '--prefix', '-'],
                                    env=environment(local, PERSONA_HOME=str(local / 'local profile')), capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            command = result.stdout + '\ncat > "$PERSONA_HOME/payload.fixture"\nprintf "%s" "$PERSONA_HOME"\n'
            payload = bytes(range(256)) * 64
            run = subprocess.run(['bash', '-c', command], input=payload, env=environment(remote), capture_output=True, timeout=10)
            self.assertEqual(run.returncode, 0, run.stderr)
            self.assertEqual(run.stdout.decode(), str(root))
            self.assertEqual((root / 'payload.fixture').read_bytes(), payload)
            self.assertFalse((local / 'local profile').exists())
            self.assertFalse((remote / '.persona').exists())

    def test_hub_unit_retains_custom_root_and_one_service_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            commands = home / 'commands'; commands.mkdir()
            executable(commands / 'systemctl', '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls.fixture"\n')
            root = home / 'profile $ with " \\ %h'
            env = environment(home, PERSONA_HOME=str(root), **{FORMER_PREFIX + 'HOME': 'ignored'})
            env['PATH'] = str(commands) + ':' + env['PATH']
            result = subprocess.run(['bash', str(ROOT / 'scripts/deploy/hub-systemd.sh')], env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            unit = home / '.config/systemd/user/personad.service'
            values = identity.service_environment(home, {})
            self.assertEqual(identity.data_dir(home, values), str(root))
            self.assertIn('personad', (home / 'calls.fixture').read_text())
            self.assertEqual(list(unit.parent.glob('*.service')), [unit])
            line = next(line for line in unit.read_text().splitlines() if line.startswith('ExecStart='))
            self.assertEqual(shlex.split(line.split('=', 1)[1])[0].replace('$$', '$').replace('%%', '%'), str(root / 'bin/personad'))

    def test_link_wrapper_exports_only_the_discovered_canonical_service_root(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            root = home / 'link profile'
            binary = root / 'bin/persona-link'; binary.parent.mkdir(parents=True)
            executable(binary, '#!/bin/sh\nprintf "%s|%s|%s" "$PERSONA_HOME" "${' + FORMER_PREFIX + 'HOME-unset}" "$1"\n')
            unit = home / '.config/systemd/user/persona-link.service'; unit.parent.mkdir(parents=True)
            unit.write_text('[Service]\nEnvironment="PERSONA_HOME=' + str(root) + '"\n')
            result = subprocess.run(['bash', str(ROOT / 'scripts/deploy/link-systemd.sh'), 'status'], env=environment(home), capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(result.stdout, f'{root}|{root}|status')


# A hang guard for one whole fixture deploy, not a speed check (#2264). The hub deploy starts about 48 Python processes
# and a nested bash for each fake ssh hop: about 7s of CPU, whose wall time grows with the machine's load (24-27s at
# load 45-50 on an 18-core Mac, past 30s at 80) without any step hanging.
DEPLOY_TIMEOUT = 120


class PersonaDeploymentScriptTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='persona-script-deploy-')
        self.addCleanup(temporary.cleanup)
        self.base = Path(temporary.name)
        self.repo = self.base / 'repo'; self.repo.mkdir()
        (self.repo / 'server').mkdir(); (self.repo / 'web').mkdir()
        shutil.copy(ROOT / 'server/build-tags.txt', self.repo / 'server/build-tags.txt')
        shutil.copytree(ROOT / 'scripts', self.repo / 'scripts', ignore=shutil.ignore_patterns('__pycache__'))
        (self.repo / 'web/package.json').write_text('{}')
        (self.repo / 'web/package-lock.json').write_text('{}')
        (self.repo / 'web/node_modules').mkdir()
        self.local = self.base / 'developer'; self.local.mkdir()
        self.remote = self.base / 'remote'; self.remote.mkdir()
        self.state = self.remote / 'deployed profile with $ " %'
        self.state.mkdir()
        (self.state / 'hub.json').write_text(json.dumps({'database_url': 'postgres://persona@localhost/persona?sslmode=disable'}))
        unit = self.remote / '.config/systemd/user/personad.service'; unit.parent.mkdir(parents=True)
        unit.write_text('[Service]\nEnvironment=' + shlex.quote('PERSONA_HOME=' + str(self.state)) + '\n')
        (unit.parent / 'personad-node.service').write_text(unit.read_text())
        self.commands = self.base / 'commands'; self.commands.mkdir()
        executable(self.commands / 'ssh', '#!' + sys.executable + '\n' + r'''
import os, subprocess, sys
args = sys.argv[1:]
while args and args[0].startswith('-'):
    key = args.pop(0)
    if key == '-o': args.pop(0)
args.pop(0)
env = {key:value for key,value in os.environ.items() if not key.startswith(('PERSONA_', 'JARVIS_'))}
env['HOME'] = env['FIXTURE_REMOTE_HOME']
result = subprocess.run(['bash', '-c', ' '.join(args)], env=env)
sys.exit(result.returncode)
''')
        executable(self.commands / 'go', '#!' + sys.executable + '\n' + r'''
import os, pathlib, sys
if sys.argv[1] == 'env':
    import json
    print(json.dumps({key: str(pathlib.Path.cwd()) for key in ('GOCACHE', 'GOMODCACHE', 'GOPATH')}))
    sys.exit(0)
if sys.argv[1] == 'test':
    assert '^TestChatHistoryGolden$' in sys.argv and './internal/assistant' in sys.argv
    pathlib.Path('golden.called').touch()
    sys.exit(0)
if sys.argv[1] == 'generate': sys.exit(0)
if sys.argv[1] == 'build':
    p = pathlib.Path(sys.argv[sys.argv.index('-o')+1]); p.parent.mkdir(parents=True, exist_ok=True)
    p.write_text('#!/bin/sh\nprintf "fixture-binary\\n"\n'); p.chmod(0o755); sys.exit(0)
sys.exit(2)
''')
        runner = self.repo / 'web/node_modules/.bin/vitest'
        runner.parent.mkdir()
        executable(runner, '''#!/bin/sh
set -eu
test -f ../server/golden.called
test "$3" = src/views/chat/chat-history.golden.test.tsx
exit "${FIXTURE_GOLDEN_STATUS:-0}"
''')
        executable(self.commands / 'npm', '#!' + sys.executable + '\n' + r'''
from pathlib import Path
import json
p = Path("dist")
(p / "assets").mkdir(parents=True, exist_ok=True)
(p / ".vite").mkdir(exist_ok=True)
(p / "index.html").write_text("Persona fixture web")
(p / "assets/main-Abcd1234.js").write_text("fixture")
(p / ".vite/manifest.json").write_text(json.dumps({
    "index.html": {"isEntry": True, "file": "assets/main-Abcd1234.js"},
}))
''')
        executable(self.commands / 'git', '#!/bin/sh\ncase "$1" in describe) printf "fixture-version\\n";; rev-parse) printf "fixture-commit\\n";; esac\n')
        executable(self.commands / 'hostname', '#!/bin/sh\nprintf "fixture-local\\n"\n')
        executable(self.commands / 'scutil', '#!/bin/sh\nexit 1\n')
        executable(self.commands / 'systemctl', '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/systemctl.fixture"\n')
        config = self.base / 'config.json'
        config.write_text(json.dumps({'hub': {'machine': 'hub-fixture'}, 'machines': [
            {'id': 'hub-fixture', 'ssh': 'hub.example.test', 'os': 'linux', 'hostnames': ['fixture-remote']},
            {'id': 'node-fixture', 'ssh': 'node.example.test', 'os': 'darwin', 'hostnames': ['fixture-node']},
            {'id': 'via-fixture', 'ssh': 'via.example.test', 'os': 'darwin', 'via': 'hub-fixture', 'hostnames': ['fixture-via']},
        ]}))
        self.env = environment(self.local, PERSONA_CONFIG=str(config), PERSONA_HOME=str(self.local / 'do-not-copy-this-root'),
                               PERSONA_SKIP_HERDR='1', FIXTURE_REMOTE_HOME=str(self.remote))
        self.env['PATH'] = str(self.commands) + ':' + self.env['PATH']

    def run_script(self, relative, *args):
        result = subprocess.run(['bash', str(self.repo / relative), *args], env=self.env, capture_output=True, text=True, timeout=DEPLOY_TIMEOUT)
        self.assertEqual(result.returncode, 0, result.stdout + '\n' + result.stderr)
        return result


    def git(self, cwd, *args):
        result = subprocess.run([GIT, '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.com', *args], cwd=cwd,
                                env=self.env, capture_output=True, text=True, timeout=30)
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def init_local_main(self):
        self.env['GIT_CONFIG_NOSYSTEM'] = '1'
        (self.commands / 'git').unlink()
        self.git(self.repo, 'init', '-q', '--initial-branch=main')
        (self.repo / '.git/info/exclude').write_text('web/node_modules\nweb/dist\ngolden.called\n__pycache__\n')
        self.git(self.repo, 'add', '-A')
        self.git(self.repo, 'commit', '-q', '--no-verify', '-m', 'fixture')
        tree = self.git(self.repo, 'rev-parse', 'HEAD^{tree}')
        self.git(self.repo, 'update-ref', 'refs/release-gate/' + tree, tree)

    def assert_refused(self, message):
        """deploy.sh web exits 2 with `message` on stderr and deploys nothing."""
        result = subprocess.run(['bash', str(self.repo / 'scripts/deploy/deploy.sh'), 'web'], env=self.env,
                                capture_output=True, text=True, timeout=DEPLOY_TIMEOUT)
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn(message, result.stderr)
        self.assertFalse((self.state / 'web/index.html').exists())


    def test_a_checkout_behind_local_main_is_refused_without_a_remote(self):
        self.init_local_main()
        self.git(self.repo, 'checkout', '-q', '--detach')
        later = self.git(self.repo, 'commit-tree', 'HEAD^{tree}', '-p', 'HEAD', '-m', 'later')
        self.git(self.repo, 'update-ref', 'refs/heads/main', later)
        self.assert_refused('checkout must contain local refs/heads/main')

    def test_web_deploy_works_with_only_local_main(self):
        self.init_local_main()
        self.assertEqual(self.git(self.repo, 'remote'), '')
        blocked = subprocess.run(['bash', str(self.repo / 'scripts/deploy/deploy.sh'), 'web'],
                                 env={**self.env, 'FIXTURE_GOLDEN_STATUS': '17'},
                                 capture_output=True, text=True, timeout=DEPLOY_TIMEOUT)
        self.assertEqual(blocked.returncode, 17, blocked.stderr)
        self.assertFalse((self.state / 'web/index.html').exists())
        self.run_script('scripts/deploy/deploy.sh', 'web')
        self.assertEqual((self.state / 'web/index.html').read_text(), 'Persona fixture web')


if __name__ == '__main__':
    unittest.main()


class PrefixParsesInSystemBash(unittest.TestCase):
    """The --prefix preamble is piped to `ssh host 'bash -s'`; on a Mac hub that is /bin/bash 3.2, which broke on a
    heredoc inside $(...) ("unexpected EOF while looking for matching `")."""

    @unittest.skipUnless(os.path.exists('/bin/bash'), 'no /bin/bash')
    def test_prefix_parses_and_resolves(self):
        with tempfile.TemporaryDirectory() as home:
            env = environment(home)
            out = subprocess.run([sys.executable, str(SCRIPT), '--service', 'hub', '--prefix', '-'],
                                 check=True, capture_output=True, text=True, env=env).stdout
            subprocess.run(['/bin/bash', '-n'], input=out, check=True, text=True)
            got = subprocess.run(['/bin/bash', '-c', 'eval "$(cat)"; printf %s "$PERSONA_HOME"'], input=out,
                                 check=True, capture_output=True, text=True, env=env).stdout
            self.assertTrue(got.startswith(home), got)
