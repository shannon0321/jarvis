from contextlib import redirect_stderr
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


SCRIPTS = Path(__file__).resolve().parent.parent
if not (SCRIPTS.parent / ".git").exists():  # privacy_check.py asks git for the checkout it is in
    raise unittest.SkipTest("the privacy check runs in a git checkout")
spec = importlib.util.spec_from_file_location("privacy_check", SCRIPTS / "privacy_check.py")
pc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pc)
# The developer's own word list settings must not reach these tests.
for key in ("PRIVACY_CHECK_WORDLIST", "PRIVACY_CHECK_REQUIRE_WORDLIST"):
    os.environ.pop(key, None)

PUBLIC_URL = "https://registry.npmjs.org/sample/-/sample-1.0.0.tgz"
UNAPPROVED_URL = "https://registry.example.invalid/sample/-/sample-1.0.0.tgz"
# Split so the repository scan of this file does not flag it.
PRIVATE_IP = "10." + "20.30.40"


def lockfile(source=PUBLIC_URL, version=3, link=False):
    package = {"version": "1.0.0", "resolved": source}
    if link:
        package["link"] = True
    if version == 1:
        return {"lockfileVersion": version, "dependencies": {"sample": package}}
    return {"lockfileVersion": version, "packages": {"node_modules/sample": package}}


class NpmSourceTests(unittest.TestCase):
    def test_public_registry(self):
        for url in [PUBLIC_URL, PUBLIC_URL.replace("sample/-/sample", "@scope/sample/-/sample"),
                    PUBLIC_URL.replace("registry.npmjs.org", "REGISTRY.NPMJS.ORG:443")]:
            with self.subTest(url=url):
                self.assertTrue(pc.npm_source_allowed(url))

    def test_unapproved_remote_sources(self):
        urls = [UNAPPROVED_URL, PUBLIC_URL.replace("https:", "http:"),
                PUBLIC_URL.replace("registry.npmjs.org", "registry.npmjs.org.example.invalid"),
                PUBLIC_URL.replace("registry.npmjs.org", "registry%2enpmjs.org"),
                PUBLIC_URL.replace("registry.npmjs.org", "registry.npmjs.org:8443"),
                PUBLIC_URL.replace("registry.npmjs.org", "registry.npmjs.org:invalid"),
                PUBLIC_URL.replace("registry.npmjs.org", "user:secret-placeholder" + "@" + "registry.npmjs.org"),
                PUBLIC_URL + "?token=secret-placeholder", PUBLIC_URL + "#secret-placeholder",
                "//registry.example.invalid/sample.tgz", "https://localhost/sample.tgz",
                "git+ssh://git@code.example.invalid/sample.git", "https://[invalid/sample.tgz",
                "https://registry.npmjs.org／registry.example.invalid/sample.tgz"]
        for url in urls:
            with self.subTest(url=url):
                self.assertFalse(pc.npm_source_allowed(url))
                self.assertFalse(pc.npm_source_allowed(url, link=True))

    def test_control_characters_and_backslashes(self):
        for char in ["\n", "\r", "\t", "\0", "\x7f", "\\"]:
            with self.subTest(char=repr(char)):
                self.assertFalse(pc.npm_source_allowed(PUBLIC_URL + char))
                self.assertFalse(pc.npm_source_allowed("https://" + char + "registry.npmjs.org/sample.tgz"))

    def test_relative_file_dependencies(self):
        for source in ["file:../sample", "file:vendor/sample", "file:../space%20name"]:
            with self.subTest(source=source):
                self.assertTrue(pc.npm_source_allowed(source))

    def test_workspace_links(self):
        for source in ["packages/sample", "../sample"]:
            with self.subTest(source=source):
                self.assertFalse(pc.npm_source_allowed(source))
                self.assertTrue(pc.npm_source_allowed(source, link=True))

    def test_file_sources_cannot_hide_remote_or_absolute_paths(self):
        for source in ["file://registry.example.invalid/sample", "file:///sample", "file:/sample",
                       "file:%2f%2fregistry.example.invalid/sample", "file:%5c%5cregistry.example.invalid/sample",
                       "file:%252f%252fregistry.example.invalid/sample", "file:https://registry.example.invalid/sample",
                       "file:../sample?token=secret-placeholder", "file:../sample#secret-placeholder",
                       "//registry.example.invalid/sample", "%2f%2fregistry.example.invalid/sample",
                       "file:../bad%0aname", "file:../bad%7fname"]:
            with self.subTest(source=source):
                self.assertFalse(pc.npm_source_allowed(source, link=True))

    def test_empty_or_non_string_source(self):
        for source in ["", None, False, 1, {}, []]:
            with self.subTest(source=source):
                self.assertFalse(pc.npm_source_allowed(source))


class CamelJoinTests(unittest.TestCase):
    # A made-up listed word that two ordinary words spell when joined in camel case (#3819).
    WORD = "lamp" + "post"

    def test_a_camel_join_is_not_the_word(self):
        for line in ['static let lampPost = "light.max"', "case .open: Theme.Icon.lampPost", "LampPost.shared"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, [self.WORD]), [])

    def test_the_word_itself_is_still_found(self):
        for line in ["deploy to lamppost", "host LAMPPOST-2", "Lamppost team", "myLamppost", "lamp" "post.example"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, [self.WORD]), [self.WORD])

    def test_one_plain_use_beside_a_camel_join_is_found(self):
        self.assertEqual(pc.problems("lampPost and lamppost", [self.WORD]), [self.WORD])

    def test_a_word_listed_with_its_camel_step_matches_every_casing(self):
        listed = "Lamp" + "Post"
        for line in ["lampPost", "lamppost", "LAMPPOST"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, [listed]), [listed])

    def test_words_with_other_characters_are_unchanged(self):
        host = "lamp" + "-post"
        self.assertEqual(pc.problems("at lamp-Post", [host]), [host])


class SecretTests(unittest.TestCase):
    """Secrets are found by their shape, without any configuration, and never printed. The samples are built from
    pieces so the repository scan of this file does not flag them."""

    BODY = "Zq8Lm2Xv9Rt4Wk7Hp3Ns6Bd1Fj5Gc0Ya"
    SAMPLES = [
        ("private key block", "-----BEGIN " + "PRIVATE KEY-----"),
        ("private key block", "-----BEGIN OPENSSH " + "PRIVATE KEY-----"),
        ("JWT", "eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiI0MiJ9.Zq8Lm2Xv9Rt4Wk7Hp3"),
        ("API key", "sk-" + BODY), ("API key", "sk-" + "ant-api03-" + BODY),
        ("GitHub token", "gh" + "p_" + BODY), ("GitHub token", "gh" + "o_" + BODY),
        ("GitHub token", "github_" + "pat_" + BODY + "_" + BODY),
        ("Google API key", "AI" + "za" + BODY + "xyz"),
        ("AWS access key id", "AK" + "IA" + "Q7RZ2M9XW4KJ8TPD"),
        ("Slack token", "xo" + "xb-" + "21" + "34" + BODY[:12]),
    ]

    def test_each_shape_is_found(self):
        for kind, secret in self.SAMPLES:
            with self.subTest(kind=kind, shape=secret[:6]):
                found = pc.problems("value: " + secret + " end", [])
                self.assertEqual([pc.private_kind(v) for v in found], [kind])

    def test_made_up_tokens_and_look_alikes_pass(self):
        for line in ["key sk-test-" + "deep-0123456789abcdefgh", "AKIA" + "IOSFODNN7EXAMPLE",
                     "gh" + "p_" + "x" * 36, "a disk-usage-and-capacity-report-for-everyone",
                     "risk-assessment-template-2026-final-version", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig",
                     "-----BEGIN CERTIFICATE-----", "the PRIVATE KEY of a pair"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, []), [])


class HomePathTests(unittest.TestCase):
    """A home directory path names its user; only placeholder names pass. Split literals keep this file clean."""

    def test_a_user_name_is_found_in_every_form(self):
        name = "jdoe" + "smith"
        for path in ["/Users/" + name, "/home/" + name + "/src", "/srv/home/" + name, "/data/Users/" + name,
                     "file://" + "/home/" + name, "file://" + "/srv/home/" + name, "dir=" + "/home/" + name,
                     "C:\\Users\\" + name, "c:\\\\Users\\\\" + name]:
            with self.subTest(path=path):
                found = pc.problems("cwd " + path + " ok", [])
                self.assertEqual([pc.private_kind(v) for v in found], ["home directory path"])

    def test_placeholders_pass(self):
        for line in ["/Users/me/code", "/home/alice", "/home/user1/x", "/home/example-other", "/Users/Shared/apps",
                     "/home/linuxbrew/.linuxbrew", "/Users/$USER", "/home/<user>/", "C:\\Users\\me", "/Users/a/b",
                     "/home/.hidden", "https://example.com/homepage/", "testdata/home/Library/Messages",
                     "../connector/testdata/home/Library", "https://docs.example.org/home/Setup"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, []), [])


class WordListTests(unittest.TestCase):
    """The names that are one person's or company's own come from word lists outside the repository."""

    def words(self, files, env=None):
        """pc.term_sources()'s words with only these word lists (name -> text) on the machine; {dir} in a variable is
        their directory."""
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            directory = home / ".config/persona"
            directory.mkdir(parents=True)
            for name, text in files.items():
                (directory / name).write_text(text)
            variables = {k: v for k, v in os.environ.items() if k not in pc.CONFIG_ENV}
            variables["XDG_CONFIG_HOME"] = str(home / ".config")
            for key, value in (env or {}).items():
                variables[key] = value.replace("{dir}", str(directory))
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)), \
                    patch.dict(os.environ, variables, clear=True):
                return pc.term_sources()[0]

    def test_listed_names_are_found_without_being_in_the_repository(self):
        sources = self.words({"private-words.txt": "internal-gw.example\n", "extra.txt": "corp-proxy.invalid\n"},
                             {"PRIVACY_CHECK_WORDLIST": "{dir}/extra.txt"})
        self.assertEqual(sources["internal-gw.example"], ["private-words.txt"])
        self.assertEqual(sources["corp-proxy.invalid"], ["PRIVACY_CHECK_WORDLIST"])
        for line, listed in [("see INTERNAL-GW.example", "internal-gw.example"),
                             ("proxy corp-proxy.invalid:8080", "corp-proxy.invalid")]:
            with self.subTest(line=line):
                found = pc.problems(line, list(sources))
                self.assertEqual(found, [listed])
                self.assertNotIn(listed, pc.private_kind(found[0], sources))

    def test_a_pattern_line_is_a_case_insensitive_regular_expression(self):
        sources = self.words({"private-words.txt": "re: (?<![a-z])zorb[-_ ]?gate(?![a-z])\n"})
        words = list(sources)
        for line in ["ZorbGate", "zorb-gate", "uses Zorb_Gate here", "zorb gate"]:
            with self.subTest(line=line):
                found = pc.problems(line, words)
                self.assertEqual([pc.private_kind(v, sources) for v in found], ["private pattern from private-words.txt"])
        for line in ["zorbgates", "azorb-gate", "gate of zorb"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, words), [])

    def test_a_bad_pattern_stops_the_scan_without_quoting_it(self):
        for expression in ["re: (zorb", "re: ", "re: z*"]:
            with self.subTest(expression=expression):
                with self.assertRaises(SystemExit) as raised:
                    self.words({"private-words.txt": expression + "\n"})
                self.assertIn("private-words.txt:1:", str(raised.exception))
                self.assertNotIn("zorb", str(raised.exception))

    def test_a_required_list_that_is_missing_or_empty_stops_the_scan(self):
        required = {"PRIVACY_CHECK_REQUIRE_WORDLIST": "1"}
        for files in ({}, {"private-words.txt": "# nothing yet\n\n"}):
            with self.subTest(files=files), self.assertRaisesRegex(SystemExit, "no word list was found"):
                self.words(files, required)
        self.assertIn("corp-proxy.invalid", self.words({"private-words.txt": "corp-proxy.invalid\n"}, required))
        self.assertEqual([w for w in self.words({}) if not w.startswith(("/Users/", "/home/"))], [])

    def test_a_named_list_that_cannot_be_read_stops_the_scan(self):
        with self.assertRaisesRegex(SystemExit, "PRIVACY_CHECK_WORDLIST"):
            self.words({}, {"PRIVACY_CHECK_WORDLIST": "{dir}/nowhere.txt"})


class AddressHintTests(unittest.TestCase):
    def test_addresses_are_still_found(self):
        short_ip = "10." + "1.2.3"  # one digit in every part: the smallest shape the hint must accept
        for ip in (PRIVATE_IP, short_ip):
            self.assertEqual(pc.problems("host " + ip + ".", []), [ip])
        email = "ops@" + "corp-mail.io"  # split so the repository scan of this file does not flag it
        for address in (email, "x9@" + "9-x.io", "a.%@" + "-x.io"):  # every class the hint takes on either side of @
            self.assertEqual(pc.problems("mail " + address + " now", []), [address])
        self.assertEqual(pc.problems("mail " + email + " now", [], emails=False), [])

    def test_personal_company_and_attribution_emails_are_not_allowlisted(self):
        # #5747: #5559 allow-listed whole domains, which would also let an employee's personal company address through.
        # Mail providers are no exception: a mailbox there is somebody's.
        addresses = ["employee.name@" + "corp-mail.com", "noreply@" + "vendor-lab.cn", "noreply@" + "vendor-lab.ai",
                     "someone@" + "anthropic.com"]
        addresses += ["someone@" + domain for domain in ("gmail.com", "qq.com", "163.com", "outlook.com", "icloud.com")]
        for address in addresses:
            with self.subTest(address=address):
                self.assertEqual(pc.problems("Co-Authored-By: Someone <" + address + ">", []), [address])
        for address in ("me@example.com", "a@b.example", "x@hub.invalid", "1+me@users.noreply.github.com",
                        "noreply@anthropic.com"):
            with self.subTest(address=address):
                self.assertEqual(pc.problems("Co-Authored-By: Someone <" + address + ">", []), [])

    def test_lines_without_the_hint_have_no_addresses(self):
        for line in ["@Override", "a @ b.io", "v1.2", "1. 2. 3. 4", "x@ example", "end."]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, []), [])


class LoopbackTests(unittest.TestCase):
    def test_both_config_and_private_word_profiles_are_scanned(self):
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            directory = home / '.config/persona'
            directory.mkdir(parents=True)
            (directory / 'config.json').write_text(json.dumps({'machine_label': 'persona-private-label'}))
            (directory / 'private-words.txt').write_text('persona-private-word\n')
            former = home / '.config' / ('jar' + 'vis')
            former.mkdir()
            (former / 'config.json').write_text(json.dumps({'machine_label': 'former-private-label'}))
            (former / 'private-words.txt').write_text('former-private-word\n')
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)):
                words = list(pc.term_sources()[0])
            self.assertIn('persona-private-label', words)
            self.assertIn('persona-private-word', words)
            self.assertIn('former-private-label', words)
            self.assertIn('former-private-word', words)

    def test_loopback_values(self):
        for value in ["127.0.0.1", "127.1.2.3", "::1", "[::1]", "0:0:0:0:0:0:0:1",
                      "127.0.0.1:18661", "http://127.0.0.1:18660", "http://127.0.0.1:18660/x", "https://127.0.0.1/",
                      "[::1]:18660", "http://[::1]:18660/", "localhost:8080", "http://localhost:8080/x",
                      " 127.0.0.1:18661 "]:
            with self.subTest(value=value):
                self.assertTrue(pc.loopback(value))
        for value in [PRIVATE_IP, "192.0.2.1", "0.0.0.0", "hub-host", "", PRIVATE_IP + ":8080",
                      "http://" + PRIVATE_IP + ":9000", "http://" + PRIVATE_IP + ":9000/x", "[fd00::1]:18660",
                      "hub-host:18660", "http://hub-host:18660", "127.0.0.1:port", "127.0.0.1:99999",
                      "user@127.0.0.1", "ssh://user@127.0.0.1:22", "localhost.example.com:8080"]:
            with self.subTest(value=value):
                self.assertFalse(pc.loopback(value))

    def test_local_notes_loopback_with_port_is_not_a_word(self):
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            spans = ["127.0.0.1:18661", "http://127.0.0.1:18660", "[::1]:18660", PRIVATE_IP + ":8080",
                     "http://" + PRIVATE_IP + ":9000"]
            (home / "CLAUDE.local.md").write_text("".join("- `" + span + "`\n" for span in spans))
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)):
                words = list(pc.term_sources()[0])
        for span in spans[:3]:
            self.assertNotIn(span, words)
        self.assertIn(PRIVATE_IP + ":8080", words)
        self.assertIn("http://" + PRIVATE_IP + ":9000", words)
        self.assertEqual(pc.problems("db at 127.0.0.1:18661, hub at http://127.0.0.1:18660/admin", words), [])
        self.assertTrue(pc.problems("db at " + PRIVATE_IP + ":8080", words))

    def test_config_loopback_is_not_a_word(self):
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            config = home / ".config/persona/config.json"
            config.parent.mkdir(parents=True)
            config.write_text(json.dumps({"hub": {"url": "http://127.0.0.1:18660"}, "lan_host": PRIVATE_IP,
                                          "local_ipv6": "[::1]"}))
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)):
                words = list(pc.term_sources()[0])
        self.assertNotIn("127.0.0.1", words)
        self.assertNotIn("[::1]", words)
        self.assertIn(PRIVATE_IP, words)
        self.assertEqual(pc.problems("hub at http://127.0.0.1:18660 or [::1]", words), [])
        self.assertIn(PRIVATE_IP, pc.problems("other machine at " + PRIVATE_IP, words))

    def test_standard_xcode_path_is_not_a_word(self):
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            config = home / ".config/persona/config.json"
            config.parent.mkdir(parents=True)
            own = "/Users/someone/Apps/Xcode-beta.app"
            config.write_text(json.dumps({"xcode": "/Applications/Xcode.app", "machines": [{"xcode": own}],
                                          "label": "/Applications/Private-Label.app"}))
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)):
                words = list(pc.term_sources()[0])
        self.assertNotIn("/Applications/Xcode.app", words)
        self.assertIn(own, words)
        self.assertIn("/Applications/Private-Label.app", words)
        self.assertEqual(pc.problems("sudo xcode-select -s /Applications/Xcode.app", words), [])

    def test_ietf_protocol_block_is_not_private(self):
        self.assertEqual(pc.problems('new Set(["100.100.100.200","168.63.129.16","192.0.0.192"])', []), [])
        self.assertIn(PRIVATE_IP, pc.problems("at " + PRIVATE_IP, []))
        home_lan = "192.168." + "1.10"
        self.assertIn(home_lan, pc.problems("at " + home_lan, []))

    def test_a_period_next_to_an_address_does_not_hide_it(self):
        # A sentence that ends on an address, or an ellipsis before one (#3924).
        for text in ("hub is at %s." % PRIVATE_IP, "hub is at %s..." % PRIVATE_IP, "...%s" % PRIVATE_IP,
                     "(%s.)" % PRIVATE_IP):
            self.assertIn(PRIVATE_IP, pc.problems(text, []), text)
        # A longer dotted run is a version or an OID, not an address.
        for text in ("v%s.5" % PRIVATE_IP, "1.%s" % PRIVATE_IP, "oid 1.3.%s.7" % PRIVATE_IP):
            self.assertEqual(pc.problems(text, []), [], text)


class ReservedDomainTests(unittest.TestCase):
    """Example domains (RFC 2606, RFC 6761) name nobody: a config that holds one as a placeholder must not make every
    me@example.com in the repository private (#6217)."""

    def test_reserved_values(self):
        for value in ["example.com", "https://example.com", "relay.example.com", "https://relay.example.com:443/x",
                      "EXAMPLE.ORG", "hub.Example.Net:18660", "example", "a.example", "foo.test", "bar.invalid",
                      "x.localhost", "example.com/privacy", " https://example.com/ ", "app.example.com",
                      "com.example.persona.test", "registry.example.invalid"]:
            with self.subTest(value=value):
                self.assertTrue(pc.reserved(value))
        # Lookalikes, a user, a bad port, and bundle ids that end in a reserved TLD (they still name their owner).
        for value in ["notexample.com", "example.com.cn", "example.co", "examples.com", "https://example.com.cn/x",
                      "foo.testing", "hub-host", "", PRIVATE_IP, "ssh://user@relay.example.com",
                      "me@example.com", "relay.example.com:port", "com.someone.persona.test", "com.someone.example"]:
            with self.subTest(value=value):
                self.assertFalse(pc.reserved(value))

    def test_config_reserved_domains_are_not_words(self):
        values = {"publish": {"site_url": "https://example.com"},
                  "app": {"push_relay": "relay.example.com", "bundle_id": "com.someone.persona.test"},
                  "android": {"application_id": "com.example.persona.test"},
                  "endpoint": "https://relay.example.com:443/x",
                  "hosts": ["foo.test", "bar.invalid", "notexample.com", "example.com.cn"]}
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            config = home / ".config/persona/config.json"
            config.parent.mkdir(parents=True)
            config.write_text(json.dumps(values))
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)):
                words = list(pc.term_sources()[0])
        for value in ["example.com", "relay.example.com", "https://relay.example.com:443/x", "foo.test", "bar.invalid",
                      "com.example.persona.test"]:
            self.assertNotIn(value, words)
        for value in ["notexample.com", "example.com.cn", "com.someone.persona.test"]:
            self.assertIn(value, words)
        self.assertEqual(pc.problems("write to me@example.com, see https://relay.example.com/x", words), [])
        self.assertEqual(pc.problems("the hub is notexample.com", words), ["notexample.com"])


class OrdinaryWordTests(unittest.TestCase):
    """A config value that is an ordinary word (a machine id named after a room) matches every variable, comment and
    environment variable of that name. A `!word` line in private-words.txt marks such a value as not private, and every
    hit names where its value comes from, so a false positive can be told from a leak without printing the value (#1065)."""

    WORD = "attic"  # a made-up machine id
    CODE = ['attic := os.Getenv("PERSONA_ATTIC")', "// the attic machine runs the node", "let attic_id = attic"]

    def scan(self, config, words):
        """pc.term_sources() with only this config and private-words.txt on the machine."""
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            directory = home / ".config/persona"
            directory.mkdir(parents=True)
            (directory / "config.json").write_text(json.dumps(config))
            (directory / "private-words.txt").write_text(words)
            env = {k: v for k, v in os.environ.items() if k not in pc.CONFIG_ENV}
            env["XDG_CONFIG_HOME"] = str(home / ".config")
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)), \
                    patch.dict(os.environ, env, clear=True):
                return pc.term_sources()

    def sources(self, config, words=""):
        return self.scan(config, words)[0]

    def words(self, config, words=""):
        return list(self.sources(config, words))

    def machines(self, *ids):
        return {"hub": {"machine": ids[0]}, "machines": [{"id": i, "ssh": i} for i in ids]}

    def test_a_config_word_is_found_without_a_waiver(self):
        words = self.words(self.machines(self.WORD))
        self.assertIn(self.WORD, words)
        for line in self.CODE:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, words), [self.WORD])

    def test_a_waived_config_word_is_not_searched(self):
        words = self.words(self.machines(self.WORD, "Cellar"), "# machine ids\n!attic\n !cellar \n")
        self.assertNotIn(self.WORD, words)
        self.assertNotIn("Cellar", words)
        for line in self.CODE + ["the Cellar build"]:
            with self.subTest(line=line):
                self.assertEqual(pc.problems(line, words), [])

    def test_a_waiver_only_takes_back_a_value_made_of_letters(self):
        values = ["attic2", "attic-box", "attic.lan", "/srv/attic", "attic box", "Küche"]
        stderr = io.StringIO()
        with redirect_stderr(stderr):
            words = self.words({"machines": [{"id": v} for v in values]}, "".join("!" + v + "\n" for v in values))
        for value in values:
            with self.subTest(value=value):
                self.assertIn(value, words)
                # A line that is not a waiver keeps what it did before: it is searched as written.
                self.assertIn("!" + value, words)
        self.assertIn("private-words.txt:1:", stderr.getvalue())
        self.assertNotIn("attic", stderr.getvalue())

    def test_a_waiver_does_not_take_back_a_listed_word(self):
        words = self.words(self.machines(self.WORD), "attic\n!attic\n")
        self.assertIn(self.WORD, words)

    def test_every_hit_names_where_its_value_came_from(self):
        config = self.machines(self.WORD)
        config["lan_host"] = "attic.lan"
        config["publish"] = {"site_url": "https://attic.lan/privacy"}
        sources = self.sources(config, "attic-team\n")
        self.assertEqual(sources[self.WORD], ["config hub.machine", "config machines.id", "config machines.ssh"])
        self.assertEqual(sources["attic.lan"], ["config lan_host", "config publish.site_url"])
        self.assertEqual(sources["attic-team"], ["private-words.txt"])
        home = [w for w in sources if w.startswith("/Users/")]
        self.assertEqual([sources[w] for w in home], [["the home directory"]])
        self.assertEqual(pc.private_kind(self.WORD, sources),
                         "private value (5 chars) from config hub.machine, config machines.id, config machines.ssh")
        self.assertEqual(pc.private_kind("attic-team", sources), "private value (10 chars) from private-words.txt")
        self.assertEqual(pc.private_kind("other-value", sources), "private value (11 chars)")

    def test_a_key_that_holds_a_value_is_not_printed(self):
        bundle = "com.zorblax.persona"  # a made-up bundle id
        config = self.machines(self.WORD)
        config["app"] = {"bundle_id": bundle}
        config["aliases"] = {self.WORD: "zorblax-box", "build.simulator": "zorblax-sim"}
        sources = self.sources(config)
        self.assertEqual(sources["zorblax-box"], ["config aliases.*"])
        # The rules that look at a key (os, simulator, url, path) see the whole key, dots and all.
        self.assertEqual(sources["zorblax-sim"], ["config aliases.*"])
        for where in sum(sources.values(), []):
            with self.subTest(where=where):
                self.assertNotIn("zorblax", where)
                self.assertNotIn(self.WORD, where.replace("config ", ""))

    def test_the_waiver_hint_only_follows_a_hit_a_waiver_can_take_back(self):
        config = self.machines(self.WORD, "Cellar")
        config["lan_host"] = "attic.lan"
        config["profile"] = "Zorb Share Prod"
        self.assertEqual(self.scan(config, "Cellar\n")[1], {self.WORD})


class AppIdentifierTests(unittest.TestCase):
    """An app identifier (a reverse-DNS value held only under a bundle_id, application_id or app_group key) matches as a
    whole identifier: what the apps derive from it with dots still matches, a longer identifier that only starts the
    same way (a public default committed on purpose) does not (#9461)."""

    BUNDLE = "com.someone.app"  # a made-up bundle id
    DERIVED = ["com.someone.app", "group.com.someone.app", "com.someone.app.watchkitapp.widgets",
               "ABCDE12345.com.someone.app", "COM.SOMEONE.APP", '"com.someone.app"', "(com.someone.app)",
               "apple/com.someone.app.plist", "com.someone.app/"]
    LONGER = ["com.someone.appd", "com.someone.app-node", "com.someone.app_test", "com.someone.apps.x",
              "net.com.someone.appx", "xcom.someone.app", "my-com.someone.app"]

    def scan(self, config, words=""):
        """pc.term_sources() with only this config and private-words.txt on the machine."""
        with tempfile.TemporaryDirectory(prefix="privacy-check-test-") as temp:
            home = Path(temp)
            directory = home / ".config/persona"
            directory.mkdir(parents=True)
            (directory / "config.json").write_text(json.dumps(config))
            (directory / "private-words.txt").write_text(words)
            env = {k: v for k, v in os.environ.items() if k not in pc.CONFIG_ENV}
            env["XDG_CONFIG_HOME"] = str(home / ".config")
            with patch.object(pc, "HOME", str(home)), patch.object(pc, "ROOT", str(home)), \
                    patch.dict(os.environ, env, clear=True):
                return list(pc.term_sources()[0])

    def hits(self, words, text):
        return pc.problems("see " + text + " here", words)

    def test_derived_identifiers_match_and_longer_ones_do_not(self):
        words = self.scan({"app": {"bundle_id": self.BUNDLE}})
        self.assertIn(self.BUNDLE, words)
        for text in self.DERIVED:
            with self.subTest(text=text):
                self.assertEqual(self.hits(words, text), [self.BUNDLE])
        for text in self.LONGER:
            with self.subTest(text=text):
                self.assertEqual(self.hits(words, text), [])
        self.assertEqual(pc.problems("apple/" + self.BUNDLE + ".plist", words), [self.BUNDLE])

    def test_every_app_identifier_key_counts(self):
        for section, key, value in [("app", "watch_widget_bundle_id", "com.someone.widgetkit"),
                                    ("app", "app_group", "group.com.someone.shared"),
                                    ("app", "watch_app_group", "group.com.someone.watch"),
                                    ("android", "application_id", "com.someone.droid")]:
            with self.subTest(key=key):
                words = self.scan({section: {key: value}})
                self.assertIn(value, words)
                self.assertEqual(self.hits(words, value + ".debug"), [value])
                self.assertEqual(self.hits(words, value + "d"), [])

    def test_the_same_value_elsewhere_keeps_the_substring_match(self):
        for config, listed in [({"app": {"bundle_id": self.BUNDLE}, "hosts": [self.BUNDLE]}, ""),
                               ({"app": {"bundle_id": self.BUNDLE}}, self.BUNDLE + "\n")]:
            with self.subTest(config=config, listed=listed):
                words = self.scan(config, listed)
                self.assertEqual(self.hits(words, self.BUNDLE + "d"), [self.BUNDLE])

    def test_other_values_keep_their_matching(self):
        # a dotted host under another key, and an app-identifier key holding something that is no reverse-DNS id
        words = self.scan({"lan_host": "build.someone.net", "app": {"bundle_id": "someoneapp"}})
        self.assertEqual(self.hits(words, "xbuild.someone.network"), ["build.someone.net"])
        self.assertEqual(self.hits(words, "someoneapps"), ["someoneapp"])


class NpmLockTests(unittest.TestCase):
    def test_public_lockfiles(self):
        for version in [1, 2, 3]:
            with self.subTest(version=version):
                self.assertEqual(pc.npm_lock_problems(json.dumps(lockfile(version=version))), [])

    def test_unapproved_lockfiles(self):
        for version in [1, 2, 3]:
            with self.subTest(version=version):
                self.assertEqual(pc.npm_lock_problems(json.dumps(lockfile(UNAPPROVED_URL, version))),
                                 [(1, "unapproved npm source")])

    def test_nested_dependencies_and_both_v2_sections(self):
        nested = lockfile(version=1)
        nested["dependencies"]["sample"]["dependencies"] = {"nested": {"resolved": UNAPPROVED_URL}}
        self.assertEqual(len(pc.npm_lock_problems(json.dumps(nested))), 1)
        combined = lockfile(UNAPPROVED_URL, version=2)
        combined["dependencies"] = nested["dependencies"]
        self.assertEqual(len(pc.npm_lock_problems(json.dumps(combined))), 2)

    def test_file_and_workspace_locks(self):
        self.assertEqual(pc.npm_lock_problems(json.dumps(lockfile("file:../sample"))), [])
        self.assertEqual(pc.npm_lock_problems(json.dumps(lockfile("packages/sample", link=True))), [])
        self.assertTrue(pc.npm_lock_problems(json.dumps(lockfile("packages/sample"))))

    def test_source_line_numbers(self):
        text = json.dumps(lockfile(UNAPPROVED_URL), indent=2)
        expected = next(n for n, line in enumerate(text.splitlines(), 1) if '"resolved"' in line)
        self.assertEqual(pc.npm_lock_problems(text), [(expected, "unapproved npm source")])

    def test_escaped_keys_and_urls(self):
        text = json.dumps(lockfile(UNAPPROVED_URL))
        text = text.replace('"resolved"', '"\\u0072esolved"')
        text = text.replace("registry.example.invalid", "registry\\u002eexample\\u002einvalid")
        self.assertEqual(pc.npm_lock_problems(text), [(1, "unapproved npm source")])

    def test_strings_that_look_like_keys_do_not_change_locations(self):
        data = lockfile(UNAPPROVED_URL)
        data["description"] = '"resolved": "placeholder"'
        self.assertEqual(len(pc.npm_lock_problems(json.dumps(data))), 1)

    def test_malformed_json_and_root(self):
        for text in ["{", "[]", "null", json.dumps(lockfile()) + "\0", '{"resolved": "unterminated}',
                     '{"unused":NaN}', '{"unused":Infinity}', '{"unused":-Infinity}']:
            with self.subTest(text=text):
                self.assertEqual(pc.npm_lock_problems(text), [(1, "invalid npm lockfile")])

    def test_duplicate_keys(self):
        for text in ['{"resolved": "' + UNAPPROVED_URL + '", "resolved": "' + PUBLIC_URL + '"}',
                     '{"name":"first","name":"second"}', '{"name":"first","\\u006eame":"second"}']:
            with self.subTest(text=text):
                self.assertEqual(pc.npm_lock_problems(text), [(1, "invalid npm lockfile")])

    def test_non_string_resolved_fields(self):
        for value in [None, False, 1, {}, []]:
            with self.subTest(value=value):
                self.assertEqual(pc.npm_lock_problems(json.dumps(lockfile(value))),
                                 [(1, "invalid npm resolved field")])

    def test_nested_non_string_resolution_does_not_hide_source(self):
        text = json.dumps(lockfile({"resolved": UNAPPROVED_URL}))
        self.assertEqual(pc.npm_lock_problems(text),
                         [(1, "invalid npm resolved field"), (1, "unapproved npm source")])

    def test_recursion_failure_fails_closed(self):
        text = json.dumps(lockfile())
        with patch.object(pc.json, "loads", side_effect=RecursionError):
            self.assertEqual(pc.npm_lock_problems(text), [(1, "invalid npm lockfile")])
        with patch.object(pc, "npm_resolutions", side_effect=RecursionError):
            self.assertEqual(pc.npm_lock_problems(text), [(1, "invalid npm lockfile")])


class PrivacyCheckIntegrationTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="privacy-check-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.repo = self.root / "repo"
        self.home = self.root / "home"
        self.repo.mkdir()
        self.home.mkdir()
        self.env = {k: v for k, v in os.environ.items()
                    if not k.startswith(("GIT_", "PRIVACY_CHECK_")) and k not in {"PYTHONPATH", "PYTHONHOME"}}
        self.env.update({"HOME": str(self.home), "XDG_CONFIG_HOME": str(self.home / ".config"),
                         "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull,
                         "GIT_AUTHOR_NAME": "Test User", "GIT_AUTHOR_EMAIL": "test@example.com",
                         "GIT_COMMITTER_NAME": "Test User", "GIT_COMMITTER_EMAIL": "test@example.com"})
        self.git("init", "-q")
        self.git("config", "core.hooksPath", "scripts/hooks")
        self.git("config", "commit.gpgSign", "false")
        self.git("config", "core.autocrlf", "false")
        (self.repo / "scripts").mkdir()
        shutil.copy2(SCRIPTS / "privacy_check.py", self.repo / "scripts/privacy_check.py")
        shutil.copytree(SCRIPTS / "hooks", self.repo / "scripts/hooks")
        (self.repo / "config.example.json").write_text("{}\n")
        self.git("add", "scripts", "config.example.json")
        self.lock = self.repo / "web/package-lock.json"
        self.lock.parent.mkdir()

    def run_command(self, *args, env=None):
        return subprocess.run(args, cwd=self.repo, env=env or self.env, capture_output=True, text=True, timeout=30)

    def git(self, *args):
        result = self.run_command("git", *args)
        if result.returncode:
            self.fail(result.stdout + result.stderr)
        return result

    def write_lock(self, source=PUBLIC_URL):
        self.lock.write_text(json.dumps(lockfile(source), indent=2) + "\n")

    def scan(self, *args, env=None):
        return self.run_command(sys.executable, str(self.repo / "scripts/privacy_check.py"), *args, env=env)

    def assert_blocked(self, result, kind="unapproved npm source"):
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn(kind, output)
        self.assertNotIn(UNAPPROVED_URL, output)
        self.assertNotIn("registry.example.invalid", output)

    def test_full_scan_blocks_without_private_configuration(self):
        self.write_lock(UNAPPROVED_URL)
        self.git("add", "web/package-lock.json")
        self.assertFalse((self.home / ".config/persona/config.json").exists())
        self.assertFalse((self.home / ".config/persona/private-words.txt").exists())
        self.assert_blocked(self.scan())

    def test_full_scan_blocks_a_listed_name_in_content_and_path(self):
        name = "internal-gw.example"
        words = self.root / "words.txt"
        words.write_text(name + "\n")
        (self.repo / "notes.md").write_text("Reads quotas from " + name.upper() + ".\n")
        (self.repo / (name + ".txt")).write_text("plain\n")
        self.git("add", "notes.md", name + ".txt")
        result = self.scan(env=dict(self.env, PRIVACY_CHECK_WORDLIST=str(words)))
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("notes.md:1: private value (%d chars) from PRIVACY_CHECK_WORDLIST" % len(name), result.stdout)
        self.assertIn(name + ".txt:path: private value", result.stdout)
        self.assertEqual(self.scan().returncode, 0, "the list is what made it private")

    def test_a_required_word_list_blocks_a_commit_without_one(self):
        self.write_lock()
        self.git("add", "web/package-lock.json")
        result = self.run_command("git", "commit", "-m", "Test public dependency source",
                                  env=dict(self.env, PRIVACY_CHECK_REQUIRE_WORDLIST="1"))
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no word list was found", result.stdout + result.stderr)

    def test_public_full_scan_passes(self):
        self.write_lock()
        self.git("add", "web/package-lock.json")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_full_scan_matches_an_app_identifier_as_a_whole_identifier(self):
        # #9461: a private bundle id no longer fails the whole-repo scan on a longer public identifier that starts the
        # same way; what is derived from it with dots still does, and the report never carries the value.
        config = self.home / ".config/persona/config.json"
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps({"app": {"bundle_id": "com.someone.app"}}))
        (self.repo / "signing.go").write_text('// defaults: com.someone.appd, com.someone.app-node\n')
        self.git("add", "signing.go")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        (self.repo / "entitlements.txt").write_text("group.com.someone.app\n")
        self.git("add", "entitlements.txt")
        result = self.scan()
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("entitlements.txt:1: private value (15 chars) from config app.bundle_id", output)
        self.assertNotIn("signing.go", output)
        self.assertNotIn("com.someone", output)

    def test_config_loopback_is_not_flagged_but_private_ip_is(self):
        config = self.home / ".config/persona/config.json"
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps({"hub": {"url": "http://127.0.0.1:18660"}, "lan_host": PRIVATE_IP}))
        (self.repo / "notes.md").write_text("The hub listens on 127.0.0.1:18660.\n")
        self.git("add", "notes.md")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        (self.repo / "hosts.md").write_text("The other machine is " + PRIVATE_IP + ".\n")
        self.git("add", "hosts.md")
        result = self.scan()
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("hosts.md:1: private IP", output)
        self.assertNotIn("notes.md", output)
        self.assertNotIn(PRIVATE_IP, output)

    def test_local_notes_loopback_with_port_is_not_flagged_but_private_address_is(self):
        (self.repo / "CLAUDE.local.md").write_text("- `127.0.0.1:18661`\n- `http://127.0.0.1:18660`\n- `[::1]:18660`\n"
                                                   "- `" + PRIVATE_IP + ":8080`\n")
        (self.repo / "db.sh").write_text("# default: 127.0.0.1:18661, hub http://127.0.0.1:18660/admin, [::1]:18660\n")
        self.git("add", "db.sh")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        (self.repo / "hosts.md").write_text("The other machine is " + PRIVATE_IP + ":8080.\n")
        self.git("add", "hosts.md")
        result = self.scan()
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("hosts.md:1:", output)
        self.assertNotIn("db.sh", output)
        self.assertNotIn(PRIVATE_IP, output)

    def test_config_example_domains_are_not_flagged_but_other_hosts_are(self):
        config = self.home / ".config/persona/config.json"
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps({"publish": {"site_url": "https://example.com"},
                                      "app": {"push_relay": "relay.example.com"}, "lan_host": "hub.notexample.com"}))
        (self.repo / "notes.md").write_text("Write to me@example.com; see https://example.com and relay.example.com.\n")
        self.git("add", "notes.md")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        (self.repo / "hosts.md").write_text("The hub is hub.notexample.com.\n")
        self.git("add", "hosts.md")
        result = self.scan()
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("hosts.md:1: private value", output)
        self.assertNotIn("notes.md", output)
        self.assertNotIn("notexample", output)

    def test_a_config_word_hit_names_its_key_and_a_waiver_clears_it(self):
        word = "attic"  # a made-up machine id that is an ordinary word (#1065)
        config = self.home / ".config/persona/config.json"
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps({"machines": [{"id": word, "ssh": word}], "lan_host": PRIVATE_IP}))
        (self.repo / "node.go").write_text('attic := os.Getenv("PERSONA_ATTIC") // the attic machine\n')
        (self.repo / "hosts.md").write_text("The other machine is " + PRIVATE_IP + ".\n")
        self.git("add", "node.go", "hosts.md")
        message = self.repo / ".git/test-message"
        message.write_text("Read the attic id from the environment\n")
        result = self.scan("--message", str(message))
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("node.go:1: private value (5 chars) from config machines.id, config machines.ssh", output)
        self.assertIn("commit message:1: private value (5 chars) from config machines.id", output)
        self.assertIn("hosts.md:1: private IP from config lan_host", output)
        self.assertIn("!<word>", result.stderr)
        self.assertNotIn(word, output.lower())
        self.assertNotIn(PRIVATE_IP, output)
        (self.home / ".config/persona/private-words.txt").write_text("!" + word + "\n!" + PRIVATE_IP + "\n")
        result = self.scan("--message", str(message))
        output = result.stdout + result.stderr
        self.assertNotIn("node.go", output)
        self.assertNotIn("commit message", output)
        self.assertIn("hosts.md:1: private IP from config lan_host", output)
        self.assertIn("private-words.txt:2:", result.stderr)
        self.assertNotIn("!<word>", result.stderr)  # what is left (an address) no waiver can take back
        self.assertNotIn(PRIVATE_IP, output)
        (self.repo / "hosts.md").unlink()
        self.git("rm", "-q", "--cached", "hosts.md")
        result = self.scan("--message", str(message))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_staged_unsafe_worktree_safe(self):
        self.write_lock(UNAPPROVED_URL)
        self.git("add", "web/package-lock.json")
        self.write_lock()
        self.assert_blocked(self.scan("--staged"))
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_staged_safe_worktree_unsafe(self):
        self.write_lock()
        self.git("add", "web/package-lock.json")
        self.write_lock(UNAPPROVED_URL)
        result = self.scan("--staged")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assert_blocked(self.scan())

    def test_nul_lockfiles_are_not_skipped_as_binary(self):
        self.write_lock()
        with self.lock.open("ab") as file:
            file.write(b"\0")
        self.git("add", "web/package-lock.json")
        self.assert_blocked(self.scan(), "invalid npm lockfile")
        self.assert_blocked(self.scan("--staged"), "invalid npm lockfile")

    def test_invalid_utf8_lockfile_is_rejected(self):
        self.write_lock()
        data = self.lock.read_bytes().replace(b'"version": "1.0.0"', b'"version": "\xff"')
        self.lock.write_bytes(data)
        self.git("add", "web/package-lock.json")
        self.assert_blocked(self.scan(), "invalid npm lockfile")
        self.assert_blocked(self.scan("--staged"), "invalid npm lockfile")

    def test_shrinkwrap_in_another_directory_is_checked(self):
        self.lock = self.repo / "packages/sample/npm-shrinkwrap.json"
        self.lock.parent.mkdir(parents=True)
        self.write_lock(UNAPPROVED_URL)
        self.git("add", "packages")
        self.assert_blocked(self.scan())
        self.assert_blocked(self.scan("--staged"))

    def test_pre_commit_blocks_index_despite_safe_worktree(self):
        self.write_lock(UNAPPROVED_URL)
        self.git("add", "web/package-lock.json")
        self.write_lock()
        result = self.run_command("git", "commit", "-m", "Test dependency source")
        self.assert_blocked(result)
        self.assertNotEqual(self.run_command("git", "rev-parse", "--verify", "HEAD").returncode, 0)

    def test_pre_commit_and_commit_msg_allow_public_lockfile(self):
        self.write_lock()
        self.git("add", "web/package-lock.json")
        self.git("commit", "-m", "Test public dependency source")

    def test_commit_msg_scans_only_the_message(self):
        # The index is the pre-commit hook's scan; commit-msg reads no file, so a staged hit does not reach it.
        self.write_lock(UNAPPROVED_URL)
        self.git("add", "web/package-lock.json")
        message = self.repo / ".git/test-message"
        message.write_text("Test dependency source\n")
        result = self.run_command(str(self.repo / "scripts/hooks/commit-msg"), str(message))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_commit_msg_keeps_private_word_check_and_redaction(self):
        self.write_lock()
        self.git("add", "web/package-lock.json")
        words = self.home / ".config/persona/private-words.txt"
        words.parent.mkdir(parents=True)
        marker = "private-marker-example"
        words.write_text(marker + "\n")
        result = self.run_command("git", "commit", "-m", "Test " + marker)
        self.assertNotEqual(result.returncode, 0)
        output = result.stdout + result.stderr
        self.assertIn("commit message:1: private value", output)
        self.assertNotIn(marker, output)


class WhatGitRecordsTests(unittest.TestCase):
    """Every mode reads what git records: a symlink's link text (never the file it points to), a type change, and a
    tracked file omitted by a sparse checkout."""

    run_command = PrivacyCheckIntegrationTests.run_command
    git = PrivacyCheckIntegrationTests.git
    scan = PrivacyCheckIntegrationTests.scan
    HIT = "private value (9 chars) from private-words.txt"

    def setUp(self):
        PrivacyCheckIntegrationTests.setUp(self)
        words = self.home / ".config/persona/private-words.txt"
        words.parent.mkdir(parents=True)
        words.write_text("secretbox\n")
        (self.repo / "link.md").write_text("a plain note\n")
        self.git("add", "link.md")
        self.git("commit", "-q", "--no-verify", "-m", "base")
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")

    def assert_hit(self, result, where):
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("%s: %s" % (where, self.HIT), result.stdout)
        self.assertNotIn("secretbox", result.stdout + result.stderr)  # the kind and origin, never the value

    def test_a_file_turned_into_a_symlink_is_scanned_by_staged_and_range(self):
        (self.repo / "link.md").unlink()
        os.symlink("/srv/secretbox/notes", self.repo / "link.md")
        self.git("add", "link.md")
        self.assertIn("T\tlink.md", self.git("diff", "--cached", "--name-status").stdout)
        self.assert_hit(self.scan("--staged"), "link.md:1")
        self.git("commit", "-q", "--no-verify", "-m", "link")
        self.assert_hit(self.scan("--range", "origin/main..HEAD"), "link.md:1")

    def test_tracked_scan_reads_the_link_text(self):
        os.symlink("/srv/secretbox/other", self.repo / "new-link")
        self.git("add", "new-link")
        self.assert_hit(self.scan(), "new-link:1")

    def test_tracked_scan_does_not_read_the_file_a_link_points_to(self):
        (self.root / "outside.md").write_text("runs on secretbox\n")
        os.symlink("../outside.md", self.repo / "out-link")
        self.git("add", "out-link")
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_worktree_scan_reads_sparse_files_and_skips_deletions(self):
        (self.repo / "docs").mkdir()
        (self.repo / "docs/note.md").write_text("runs on secretbox\n")
        (self.repo / "gone.md").write_text("tested on secretbox\n")
        self.git("add", "docs/note.md", "gone.md")
        self.git("commit", "-q", "--no-verify", "-m", "notes")
        self.git("sparse-checkout", "set", "--no-cone", "/scripts/", "/config.example.json", "/link.md", "/gone.md")
        (self.repo / "gone.md").unlink()  # deleted, not staged: the index still records it
        self.assertFalse((self.repo / "docs/note.md").exists())
        result = self.scan()
        self.assert_hit(result, "docs/note.md:1")
        self.assertNotIn("gone.md", result.stdout)


class RangeAndPushTests(unittest.TestCase):
    """--range scans what a branch adds on top of its base (and its messages); pre-push runs it on pushed commits."""

    # The integration tests' temporary repository and helpers, without running their tests again.
    run_command = PrivacyCheckIntegrationTests.run_command
    git = PrivacyCheckIntegrationTests.git
    scan = PrivacyCheckIntegrationTests.scan

    def setUp(self):
        PrivacyCheckIntegrationTests.setUp(self)
        words = self.home / ".config/persona/private-words.txt"
        words.parent.mkdir(parents=True)
        words.write_text("secretbox\n")
        (self.repo / "old.md").write_text("an old note about secretbox\n")  # on main already: not this branch's doing
        self.git("add", "old.md")
        self.git("commit", "-q", "--no-verify", "-m", "base")
        self.git("branch", "-M", "main")
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")
        self.git("checkout", "-q", "-b", "topic")

    def commit(self, name, text, message="change"):
        (self.repo / name).write_text(text)
        self.git("add", name)
        self.git("commit", "-q", "--no-verify", "-m", message)

    def test_range_scans_only_what_the_branch_changes(self):
        self.commit("clean.md", "nothing private here\n")
        result = self.scan("--range", "origin/main..HEAD")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.commit("new.md", "runs on secretbox\n")
        result = self.scan("--range", "origin/main..HEAD")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("new.md:1: private value", result.stdout)
        self.assertNotIn("old.md", result.stdout)
        self.assertNotIn("secretbox", result.stdout + result.stderr)

    def test_range_reads_the_head_not_the_worktree(self):
        self.commit("new.md", "runs on secretbox\n")
        (self.repo / "new.md").write_text("fixed locally, not committed\n")
        self.assertNotEqual(self.scan("--range", "origin/main..HEAD").returncode, 0)

    def test_range_scans_commit_messages(self):
        self.commit("clean.md", "nothing private here\n", message="tested on secretbox")
        result = self.scan("--range", "origin/main..HEAD")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("message:1: private value", result.stdout)

    def test_worktree_reads_the_branch_and_its_uncommitted_changes_from_disk(self):
        self.commit("fixed.md", "runs on secretbox\n")
        (self.repo / "fixed.md").write_text("fixed locally, not committed\n")
        self.assertEqual(self.scan("--range", "origin/main..HEAD", "--worktree").returncode, 0)
        (self.repo / "staged.md").write_text("staged on secretbox\n")
        self.git("add", "staged.md")
        (self.repo / "old.md").write_text("an old note about secretbox\nedited on secretbox\n")
        (self.repo / "untracked.md").write_text("drafted on secretbox\n")
        (self.repo / ".gitignore").write_text("ignored.md\n")
        (self.repo / "ignored.md").write_text("ignored on secretbox\n")
        result = self.scan("--range", "origin/main..HEAD", "--worktree")
        self.assertNotEqual(result.returncode, 0)
        files = sorted(line.split(": ")[0] for line in result.stdout.splitlines())
        self.assertEqual(files, ["old.md:1", "old.md:2", "staged.md:1", "untracked.md:1"])
        self.assertNotIn("secretbox", result.stdout + result.stderr)
        self.git("commit", "-q", "--no-verify", "-am", "tested on secretbox")
        self.assertIn("message:1: private value", self.scan("--range", "origin/main..HEAD", "--worktree").stdout)

    def test_worktree_wants_a_range_that_ends_at_head(self):
        self.commit("clean.md", "nothing private here\n")
        for args in (("--worktree",), ("--range", "origin/main..main", "--worktree"),
                     ("--staged", "--range", "origin/main..HEAD", "--worktree")):
            with self.subTest(args=args):
                result = self.scan(*args)
                self.assertNotEqual(result.returncode, 0)
                self.assertRegex(result.stderr, r"^privacy_check: [^\n]*\n$")

    def test_range_reads_every_changed_file_and_message_of_several_commits(self):
        (self.repo / "docs/sub dir").mkdir(parents=True)
        self.commit("a.md", "one\nsecretbox two\n", message="first")
        self.commit("docs/sub dir/b.md", "clean\n", message="second, tried on secretbox")
        self.commit("fixed.md", "secretbox\n", message="third")
        self.commit("fixed.md", "fixed\n", message="fourth")
        self.commit("gone.md", "secretbox\n", message="fifth")
        self.git("rm", "-q", "gone.md")
        self.git("commit", "-q", "--no-verify", "-m", "sixth\n\nbody line on secretbox")
        (self.repo / "bin.dat").write_bytes(b"\0secretbox\n")
        self.commit("docs/sub dir/c.md", "x\n\nsecretbox at " + PRIVATE_IP + "\n", message="seventh")
        self.git("add", "bin.dat")
        self.git("commit", "-q", "--no-verify", "-m", "eighth")
        self.commit("old.md", "an old note\nstill secretbox\n", message="ninth")
        commits = {self.git("rev-parse", "HEAD~%d" % n).stdout.strip()[:9]: n for n in range(9)}
        result = self.scan("--range", "origin/main..HEAD")
        self.assertNotEqual(result.returncode, 0)
        flagged = [(commits[c], line) for c, line in
                   (re.match(r"commit (\w+) message:(\d+)", l).groups() for l in result.stdout.splitlines()
                    if l.startswith("commit "))]
        self.assertEqual(flagged, [(3, "3"), (7, "1")])  # the sixth and second commits, newest first
        files = sorted(l for l in result.stdout.splitlines() if not l.startswith("commit "))
        self.assertEqual(files, ["a.md:2: private value (9 chars) from private-words.txt",
                                 "docs/sub dir/c.md:3: private IP",
                                 "docs/sub dir/c.md:3: private value (9 chars) from private-words.txt",
                                 "old.md:2: private value (9 chars) from private-words.txt"])
        self.assertIn("6 hit(s)", result.stderr)

    def test_range_reads_every_message_with_one_git_log(self):
        self.commit("one.md", "1\n", message="first\n\nwith a body")
        self.commit("two.md", "2\n", message="second")
        base = self.git("rev-parse", "origin/main").stdout.strip()
        head = self.git("rev-parse", "HEAD").stdout.strip()
        with patch.object(pc, "ROOT", str(self.repo)):
            with patch.object(pc.subprocess, "run", wraps=subprocess.run) as run:
                messages = pc.commit_messages(base, head)
            self.assertEqual(run.call_count, 1)
            self.assertEqual(pc.commit_messages(head, head), [])
        self.assertEqual(messages, [(head, "second\n"), (self.git("rev-parse", "HEAD~1").stdout.strip(), "first\n\nwith a body\n")])

    def test_range_fails_closed_on_unexpected_git_log_output(self):
        for output in (b"not-an-oid\0message\0", b"%s\0message" % (b"a" * 40), b"%s\0" % (b"a" * 40)):
            with self.subTest(output=output), patch.object(pc, "git", return_value=output):
                with self.assertRaises(ValueError):
                    pc.commit_messages("base", "head")
        with patch.object(pc, "commit_messages", side_effect=ValueError("broken log")), \
                patch.object(pc, "term_sources", return_value=({}, set())), \
                patch.object(pc, "module_paths", return_value=None), patch.object(pc, "commit_range", return_value=("b", "h")), \
                patch.object(pc, "git", return_value=b""), patch.object(sys, "argv", ["privacy_check", "--range", "b..h"]):
            with self.assertRaisesRegex(SystemExit, "scan did not complete"):
                pc.main()

    def test_range_wants_two_ends(self):
        self.assertNotEqual(self.scan("--range", "HEAD").returncode, 0)

    def push_to(self, remote):
        return self.run_command("git", "push", "-q", str(remote), "topic")

    def test_pre_push_refuses_private_values_and_lets_clean_pushes_through(self):
        remote = self.root / "remote.git"
        self.run_command("git", "init", "-q", "--bare", str(remote))
        self.commit("clean.md", "nothing private here\n")
        result = self.push_to(remote)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.commit("new.md", "runs on secretbox\n")
        result = self.push_to(remote)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("pre-push: refused", result.stderr)
        self.assertNotIn("secretbox", result.stdout + result.stderr)

    def test_pre_push_scans_first_push_against_main(self):
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")
        remote = self.root / "remote.git"
        self.run_command("git", "init", "-q", "--bare", str(remote))
        clean = self.push_to(remote)
        self.assertEqual(clean.returncode, 0, clean.stdout + clean.stderr)
        self.git("checkout", "-q", "-b", "private-topic")
        self.commit("new.md", "runs on secretbox\n")
        result = self.run_command("git", "push", "-q", str(remote), "private-topic")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("pre-push: refused", result.stderr)
        self.assertNotIn("secretbox", result.stdout + result.stderr)
        self.assertNotEqual(self.run_command("git", "--git-dir", str(remote), "rev-parse", "--verify",
                                            "refs/heads/private-topic").returncode, 0)

    def test_pre_push_falls_back_to_existing_remote_ref(self):
        self.git("update-ref", "-d", "refs/remotes/origin/main")
        remote = self.root / "remote.git"
        self.run_command("git", "init", "-q", "--bare", str(remote))
        self.git("push", "--no-verify", "-q", str(remote), "topic")
        self.commit("clean.md", "nothing private here\n")
        result = self.push_to(remote)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.commit("new.md", "runs on secretbox\n")
        result = self.push_to(remote)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("pre-push: refused", result.stderr)
        deleted = self.run_command("git", "push", "-q", str(remote), ":topic")
        self.assertEqual(deleted.returncode, 0, deleted.stdout + deleted.stderr)

    def test_pre_push_refuses_new_branch_without_a_scan_base(self):
        self.git("update-ref", "-d", "refs/remotes/origin/main")
        self.git("branch", "-D", "main")
        remote = self.root / "remote.git"
        self.run_command("git", "init", "-q", "--bare", str(remote))
        result = self.push_to(remote)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("cannot find a scan base", result.stderr)

    def orphan(self, branch, text, message="screenshots"):
        """A one-commit branch holding only shot.md, sharing no history with the others (a PR's screenshot branch)."""
        blob = subprocess.run(["git", "hash-object", "-w", "--stdin"], input=text, cwd=self.repo, env=self.env,
                              capture_output=True, text=True, check=True).stdout.strip()
        tree = subprocess.run(["git", "mktree"], input="100644 blob %s\tshot.md\n" % blob, cwd=self.repo, env=self.env,
                              capture_output=True, text=True, check=True).stdout.strip()
        commit = self.git("commit-tree", tree, "-m", message).stdout.strip()
        self.git("update-ref", "refs/heads/" + branch, commit)
        return commit

    def assert_refused_cleanly(self, result, ref):
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("pre-push: refused %s;" % ref, result.stderr)
        self.assertIn('AGENTS/12-version-and-policies.md', result.stderr)
        self.assertNotIn("Traceback", result.stdout + result.stderr)
        self.assertNotIn("secretbox", result.stdout + result.stderr)

    def test_pre_push_scans_an_orphan_branch_whole(self):
        remote = self.root / "remote.git"
        self.run_command("git", "init", "-q", "--bare", str(remote))
        self.orphan("shots", "a clean picture\n")
        result = self.run_command("git", "push", "-q", str(remote), "shots")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        for branch, text, message, hit in (("shots-file", "taken on secretbox\n", "screenshots", "shot.md:1"),
                                           ("shots-message", "clean\n", "taken on secretbox", " message:1")):
            with self.subTest(branch=branch):
                self.orphan(branch, text, message)
                result = self.run_command("git", "push", "-q", str(remote), branch)
                self.assert_refused_cleanly(result, "refs/heads/" + branch)
                self.assertIn(hit + ": private value", result.stderr)

    def test_pre_push_public_origin_refuses_wrong_root(self):
        self.commit("clean.md", "nothing private here\n")
        head = self.git("rev-parse", "HEAD").stdout.strip()
        zero = "0" * 40
        hook = str(self.repo / "scripts/hooks/pre-push")
        result = subprocess.run(
            [hook, "origin", "https://github.com/shannon0321/jarvis.git"],
            input=f"refs/heads/topic {head} refs/heads/main {zero}\n",
            cwd=self.repo, env=self.env, capture_output=True, text=True,
        )
        self.assert_refused_cleanly(result, "refs/heads/main")
        self.assertIn("4aafe82d92435bf2756f73f43196d13c24a00fb7", result.stderr)

    def test_range_with_unrelated_ends_scans_the_whole_head(self):
        self.orphan("shots", "a clean picture\n", message="clean")
        self.assertEqual(self.scan("--range", "HEAD..shots").returncode, 0)
        result = self.scan("--range", "shots..HEAD")  # every file of HEAD, old.md included
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("old.md:1: private value", result.stdout)
        self.orphan("shots", "clean\n", message="fix\n\ntaken on secretbox")
        self.assertIn(" message:3: private value", self.scan("--range", "HEAD..shots").stdout)
        for args in (("--range", "nosuch..HEAD"), ("--range",), ("--message", str(self.root / "missing.txt")),
                     ("--staged", "--commit-msg", str(self.root / "missing.txt"))):
            with self.subTest(args=args):
                result = self.scan(*args)
                self.assertNotEqual(result.returncode, 0)
                self.assertRegex(result.stderr, r"^privacy_check: [^\n]*\n$")


class MessageTests(unittest.TestCase):
    """--message reads text recorded as it is (a commit message supplied from a file); --commit-msg (the commit-msg hook)
    reads the lines `git commit` records out of the file it hands the hook."""

    run_command = PrivacyCheckIntegrationTests.run_command
    git = PrivacyCheckIntegrationTests.git
    scan = PrivacyCheckIntegrationTests.scan

    def setUp(self):
        PrivacyCheckIntegrationTests.setUp(self)
        self.git("rm", "-qf", "scripts/hooks/pre-commit")  # only commit-msg: the staged content is clean
        words = self.home / ".config/persona/private-words.txt"
        words.parent.mkdir(parents=True)
        words.write_text("secretbox\n")
        (self.repo / "old.md").write_text("an old note about secretbox\n")
        self.git("add", "old.md")
        self.git("commit", "-q", "--no-verify", "-m", "base")
        self.git("checkout", "-q", "-b", "secretbox-cleanup")  # the status comments name the branch
        (self.repo / "secretbox-notes.txt").write_text("untracked\n")  # and untracked files
        (self.repo / "old.md").write_text("an old note\n")  # takes the value out: `commit -v` shows it in its diff
        self.git("add", "old.md")
        # An editor that puts a title above what git wrote into the message file.
        self.editor = self.root / "editor.sh"
        self.editor.write_text('#!/bin/sh\n{ printf "%s\\n" "$TITLE"; cat "$1"; } > "$1.new" && mv "$1.new" "$1"\n')
        self.editor.chmod(0o755)

    def commit(self, *args, title=None, editor=None):
        """git commit with the hook; with an editor when a title is given."""
        env = dict(self.env)
        if title is not None:
            env.update({"GIT_EDITOR": str(editor or self.editor), "TITLE": title})
        return self.run_command("git", "commit", "-q", *args, env=env)

    def assert_refused(self, result, where=None):
        output = result.stdout + result.stderr  # git sends a hook's output to stderr
        self.assertNotEqual(result.returncode, 0, output)
        self.assertRegex(output, r"commit message:%s: private value" % (r"\d+" if where is None else where))
        self.assertNotIn("secretbox", output)

    def assert_accepted(self, result, recorded=None):
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        if recorded is not None:
            self.assertEqual(self.git("log", "-1", "--format=%B").stdout.strip(), recorded)

    def test_message_checks_every_line(self):
        body = self.root / "pr.txt"
        body.write_text("fix: a clean title\n\n## Summary on secretbox\n\n- clean\n")
        self.assert_refused(self.scan("--message", str(body)), 3)

    def test_hook_checks_the_hash_lines_that_m_records(self):
        self.assert_refused(self.commit("-m", "fix: a clean title", "-m", "## Tested on secretbox"), 3)
        body = self.root / "message.txt"
        body.write_text("fix: a clean title\n\n# Tested on secretbox\n")
        self.assert_refused(self.commit("-F", str(body)), 3)

    def test_hook_skips_what_git_drops_after_the_editor(self):
        self.assert_accepted(self.commit("-v", title="fix: a clean title"), "fix: a clean title")

    def test_hook_checks_what_the_editor_keeps(self):
        self.assert_refused(self.commit("-v", title="fix: tested on secretbox"), 1)

    def test_hook_follows_the_comment_string(self):
        # core.commentString is a synonym of core.commentChar; git uses the one set last, here ";".
        self.git("config", "core.commentChar", "%")
        self.git("config", "core.commentString", ";")
        self.assert_refused(self.commit("-v", title="## Tested on secretbox"), 1)
        self.assert_accepted(self.commit("-v", title="fix: a clean title"))

    def test_hook_follows_commit_cleanup(self):
        # whitespace: git records its comment block after the editor, which names the branch.
        self.git("config", "commit.cleanup", "whitespace")
        self.assert_refused(self.commit(title="fix: a clean title"))
        # strip: git drops the comment lines of -m too.
        self.git("config", "commit.cleanup", "strip")
        self.assert_accepted(self.commit("-m", "fix: a clean title", "-m", "# dropped on secretbox"), "fix: a clean title")

    def test_hook_splits_lines_as_git_does(self):
        # Git ends a line only at \n: what follows a \r stays in the recorded line, and with CRLF line ends the
        # scissors line ends nothing, so `commit -v` records the diff below it with the removed value.
        self.assert_refused(self.commit(title="fix: a clean title\r# tested on secretbox"), 1)
        crlf = self.root / "crlf-editor.sh"
        crlf.write_text('#!/bin/sh\n{ printf "%s\\n" "$TITLE"; cat "$1"; } | awk \'{ printf "%s\\r\\n", $0 }\' > "$1.new"'
                        ' && mv "$1.new" "$1"\n')
        crlf.chmod(0o755)
        self.assert_refused(self.commit("-v", title="fix: a clean title", editor=crlf))


class GitBatchTests(unittest.TestCase):
    """Index/commit reads retain exact git-show bytes without one process per file."""

    run_command = PrivacyCheckIntegrationTests.run_command
    git = PrivacyCheckIntegrationTests.git

    def setUp(self):
        PrivacyCheckIntegrationTests.setUp(self)
        self.payloads = {"notes with spaces.md": b"first\nsecond\n", "empty.txt": b"",
                         "binary.dat": b"head\0body\xff\ntail", "odd\nname.md": b"linebreak filename\n"}
        for name, data in self.payloads.items():
            (self.repo / name).write_bytes(data)
        self.git("add", *self.payloads)
        self.git("commit", "-q", "--no-verify", "-m", "batch fixture")

    def test_exact_index_and_commit_bytes_even_when_worktree_changes(self):
        for prefix in (":", "HEAD:"):
            with self.subTest(prefix=prefix), patch.object(pc, "ROOT", str(self.repo)):
                for name in self.payloads:
                    (self.repo / name).write_bytes(b"worktree changed\n")
                actual = pc.git_file_data(list(self.payloads) + ["missing.txt"], prefix)
                self.assertEqual(actual, self.payloads)
                for name, expected in actual.items():
                    self.assertEqual(pc.git("show", prefix + name), expected)

    def test_regular_paths_use_one_git_process(self):
        names = [name for name in self.payloads if "\n" not in name]
        with patch.object(pc, "ROOT", str(self.repo)), patch.object(pc.subprocess, "run", wraps=subprocess.run) as run:
            self.assertEqual(pc.git_file_data(names, "HEAD:"), {name: self.payloads[name] for name in names})
        # Git before 2.36 refuses -z first and is asked again one per line (#3224): still not one process per file
        takes_z = subprocess.run(["git", "cat-file", "--batch", "-z"], cwd=self.repo, input=b"", capture_output=True).returncode != 129
        self.assertEqual(run.call_count, 1 if takes_z else 2)
        self.assertIn("--batch", run.call_args.args[0])
        self.assertEqual(run.call_args.kwargs["timeout"], 120)

    def old_git_path(self):
        """A PATH whose git refuses `cat-file -z` as Git before 2.36 does (exit 129) and is the real Git otherwise."""
        real = shutil.which("git")
        stand_in = self.root / "old-git"
        stand_in.mkdir()
        script = stand_in / "git"
        script.write_text("#!/bin/sh\ncat=\nfor a in \"$@\"; do\n  [ \"$a\" = cat-file ] && cat=1\n"
                          "  if [ -n \"$cat\" ] && [ \"$a\" = -z ]; then echo \"error: unknown switch \\`z'\" >&2; exit 129; fi\n"
                          f"done\nexec '{real}' \"$@\"\n")
        script.chmod(0o755)
        return str(stand_in) + os.pathsep + os.environ.get("PATH", "")

    def test_git_without_cat_file_z_reads_the_same_objects(self):
        # #3224: Git 2.30 (Debian 11) has no -z for cat-file; the requests go one per line instead
        names = [name for name in self.payloads if "\n" not in name]
        with patch.dict(os.environ, {"PATH": self.old_git_path()}), patch.object(pc, "ROOT", str(self.repo)), \
                patch.object(pc.subprocess, "run", wraps=subprocess.run) as run:
            for prefix in (":", "HEAD:"):
                with self.subTest(prefix=prefix):
                    self.assertEqual(pc.git_file_data(list(self.payloads) + ["missing.txt"], prefix), self.payloads)
        batches = [c.args[0] for c in run.call_args_list if "cat-file" in c.args[0]]
        self.assertEqual(batches, [["git", "-C", str(self.repo), "cat-file", "--batch", "-z"],
                                   ["git", "-C", str(self.repo), "cat-file", "--batch"]] * 2)
        self.assertEqual(run.call_args_list[1].kwargs["input"], b"".join(b":" + n.encode() + b"\n" for n in names + ["missing.txt"]))

    def test_commit_and_merge_scans_complete_with_git_without_cat_file_z(self):
        # the pre-commit hook's --staged scan and the push hook's --range scan both read the objects in one batch
        env = dict(self.env, PATH=self.old_git_path())
        (self.repo / "next.md").write_text("next\n")
        self.git("add", "next.md")
        for args in (("--staged",), ("--range", "HEAD~1..HEAD")):
            if args[0] == "--range":
                self.git("commit", "-q", "--no-verify", "-m", "next")
            with self.subTest(args=args):
                result = self.run_command(sys.executable, str(self.repo / "scripts/privacy_check.py"), *args, env=env)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("privacy_check: clean", result.stdout + result.stderr)

    def test_other_batch_failures_are_not_retried(self):
        failed = subprocess.CalledProcessError(128, ["git"], stderr=b"fatal: not a git repository")
        with patch.object(pc.subprocess, "run", side_effect=failed) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                pc.git_file_data(["one.txt"], "HEAD:")
        self.assertEqual(run.call_count, 1)

    def test_truncated_or_invalid_batch_output_is_rejected(self):
        for output in (b"", b"invalid\n", b"oid blob 5\nabc\n", b"oid blob 0\nx", b"oid blob 0\n\nextra"):
            with self.subTest(output=output), patch.object(pc.subprocess, "run", return_value=subprocess.CompletedProcess([], 0, output)):
                with self.assertRaises(ValueError):
                    pc.git_file_data(["one.txt"], "HEAD:")

    def test_main_fails_closed_if_batch_read_fails(self):
        with patch.object(pc, "git_file_data", side_effect=ValueError("broken batch")), \
                patch.object(pc, "term_sources", return_value=({}, set())), patch.object(pc, "module_paths", return_value=None), \
                patch.object(pc, "git", return_value=b"one.txt\0"), patch.object(sys, "argv", ["privacy_check", "--staged"]):
            with self.assertRaisesRegex(SystemExit, "scan did not complete"):
                pc.main()


class URLTermTests(unittest.TestCase):
    def test_a_shared_host_keeps_the_path(self):
        self.assertEqual(pc.url_term("https://docs.google.com/document/d/abc123/edit?usp=sharing"),
                         "docs.google.com/document/d/abc123/edit")
        self.assertEqual(pc.url_term("https://docs.google.com/"), "")

    def test_an_own_host_is_the_host(self):
        self.assertEqual(pc.url_term("https://hub.example.test:18660/path"), "hub.example.test")
        self.assertEqual(pc.url_term("someone.github.io/privacy"), "someone.github.io")


if __name__ == "__main__":
    unittest.main()
