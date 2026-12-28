"""schema/wire (#9117, #7891 stage 5): the generated hub wire types match their schemas, and every sample the shared
fixtures hold for them is exactly what the schema describes.

    python3 scripts/test/test_wire_schema.py

The generator's --check covers all generated files (schema/extension and schema/wire), so nobody can edit one by hand.
A sample must name no field the schema lacks, at any depth, and miss no required one: a generated client type would
otherwise drop it or fail on it, changing the bytes it writes back. Every definition is reached by some sample.
"""

import functools
import importlib.util
import json
import os
import re
import runpy
import subprocess
import sys
import unittest
from pathlib import Path

IMPLEMENTATION_ROOT = Path(__file__).resolve().parents[2]


def _source_root():
    configured = os.environ.get("PERSONA_CI_SOURCE_ROOT")
    if configured:
        if not Path(configured).is_absolute():
            raise ValueError("PERSONA_CI_SOURCE_ROOT must be absolute")
        return Path(configured)
    return IMPLEMENTATION_ROOT


ROOT = _source_root()
WIRE = ROOT / "schema" / "wire"
FIXTURES = ROOT / "spec" / "fixtures"
GENERATOR = IMPLEMENTATION_ROOT / "scripts" / "gen" / "extension_schema.py"

spec = importlib.util.spec_from_file_location("test_extension_schema", IMPLEMENTATION_ROOT / "scripts/test/test_extension_schema.py")
ext = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ext)


def cases(name):
    return json.loads((FIXTURES / name).read_text())["cases"]


def recent_setups():
    """(definition, sample) of every setup in recents/recent_setups.json."""
    for c in cases("recents/recent_setups.json"):
        i, e = c.get("input", {}), c.get("expected", {})
        for key in ("before", "entries"):
            for s in i.get(key, []):
                yield "RecentSetup", f"{c['name']}.input.{key}", s
        if "setup" in i:
            yield "RecentSetup", f"{c['name']}.input.setup", i["setup"]
        for s in e.get("after", []):
            yield "RecentSetup", f"{c['name']}.expected.after", s


def domain_cases(domain, but=None):
    """(where, case) of every case in spec/fixtures/<domain>/*.json, but one that holds none."""
    for path in sorted((FIXTURES / domain).glob("*.json")):
        if path.name == but:
            continue
        for c in cases(f"{domain}/{path.name}"):
            yield f"{domain}/{path.name} {c['name']}", c


def todo_views():
    """(definition, sample) of every view todo-view expects, the list counts, rounds, results, recaps, supervision logs, item details and decision pushes."""
    for where, c in domain_cases("todo-view"):
        view = c["expected"]["view"]
        yield "TodoSummary", f"{where}.expected.view", view
        if line := view.get("line"):
            # Verify the present producer's vocabulary. A consumer can still read a newer, unknown line or argument.
            yield "TodoLineKey", f"{where}.expected.view.line.key", line["key"]
            for key in line.get("args", {}):
                yield "TodoLineArg", f"{where}.expected.view.line.args", key
    for where, c in domain_cases("todo-actions"):
        yield "TodoSummary", f"{where}.expected.view", c["expected"]["view"]
    for where, c in domain_cases("todo-counts"):
        yield "TodoCounts", f"{where}.expected.counts", c["expected"]["counts"]
    for where, c in domain_cases("todo-rounds"):
        e = c["expected"]
        yield "TodoTimeline", f"{where}.expected.timeline", e["timeline"]
        for i, r in enumerate(e.get("results", [])):
            yield "TodoResult", f"{where}.expected.results[{i}]", r
        if "recap" in e:
            yield "TodoRecap", f"{where}.expected.recap", e["recap"]
        yield "TodoItemDetail", f"{where} (the item route's)", item_detail(e)
    replies = "main-replies.json"  # the route's own answer, as the task panel's test replays it
    logs = [(f"{where}.expected.supervision", c["expected"]["supervision"]) for where, c in domain_cases("supervision-log", but=replies)]
    for where, log in [*logs, (f"supervision-log/{replies}", json.loads((FIXTURES / "supervision-log" / replies).read_text()))]:
        yield "TodoSupervisionLog", where, log
        yield "TodoItemDetail", f"{where} (the item route's)", {"supervision": log}
    for where, c in domain_cases("todo-push"):
        yield "TodoDecidePush", f"{where}.expected.todo", c["expected"]["todo"]


def item_detail(expected):
    """What GET /api/v1/todos/{id} carries beside the row for a todo-rounds case (#10465): the rounds the paper shows
    (the case's latest), how many there are, its recap and results."""
    rounds = expected["timeline"]["rounds"]
    detail = {"rounds": [r for r in rounds if r["id"] in expected.get("latest", [])], "rounds_total": len(rounds)}
    for key in ("recap", "results"):
        if key in expected:
            detail[key] = expected[key]
    return detail


def wire_samples(domain):
    """The named wire definitions carried in a domain's shared fixtures."""
    for where, c in domain_cases(domain):
        yield c["definition"], where, c["sample"]


def hub_samples(file):
    return json.loads((FIXTURES / "wire" / f"{file}.json").read_text())


def session_wire_input(name):
    return next(case["input"] for case in hub_samples("sessions") if case["name"] == name)


def turn_model_samples():
    yield from wire_samples("turn-model")
    for index, session in enumerate(session_wire_input("session_turn_facets")["sessions"]):
        yield "SessionFacets", f"wire/sessions.json session_turn_facets.sessions[{index}].facets", session["facets"]


def harness_samples():
    yield from wire_samples("harness-caps")
    catalog = session_wire_input("cli_slash_commands")
    location = "wire/sessions.json cli_slash_commands"
    yield "SlashCommandCatalog", location, catalog
    for index, command in enumerate(catalog["commands"]):
        where = f"{location}.commands[{index}]"
        yield "SlashCommand", where, command
        yield "SlashExecution", f"{where}.execution", command["execution"]


def continuity_samples():
    for case in hub_samples("item_events"):
        if case["name"] == "session_rollover":
            yield "SessionRolloverWire", case["name"], case["input"]
    for case in hub_samples("items"):
        if case["name"] == "items_user_input_index":
            yield "UserInputIndex", case["name"], case["input"]
        if case["name"] == "items_continuity":
            item = case["input"]["items"][0]
            yield "TranscriptReceipt", case["name"], item["receipt"]
            yield "DecisionResumedWire", case["name"], item["injected"]


def transcript_samples():
    """The hub's generated history samples, including socket compatibility cases."""
    live_types = {"text_patch": "SessionTextPatch", "delta": "SessionTextDeltaWire",
                  "turn.started": "TurnBoundaryWire", "turn.ended": "TurnBoundaryWire"}
    for file in ("items", "item_events", "compatibility"):
        path = f"wire/{file}.json"
        for case in hub_samples(file):
            value = case["input"]
            where = f"{path} {case['name']}"
            if file == "items":
                if case["name"] == "items_user_input_index":
                    continue
                definition = {
                    "items_http_fragment": "ItemPageFragment",
                }.get(case["name"], "ItemsPageWire")
                yield definition, where, value
                if case["name"] == "items_continuity":
                    yield "TranscriptPayloadWire", where, project(wire_schemas()["transcript.schema.json"]["$defs"]["TranscriptPayloadWire"], value["items"][0])
            elif value.get("type") == "items" and case["expected"]["accepted"]:
                yield "ItemsEventWire", where, value
            elif case["name"] == "item_upsert_fragment":
                yield "ItemFragment", f"{where}.item_fragment", value["item_fragment"]
            elif value.get("type") in live_types:
                yield live_types[value["type"]], where, value


def project(schema, value):
    # These definitions own part of a larger response. Validate the fields they
    # cover without absorbing unrelated card bodies or chat-only details.
    return {key: value[key] for key in schema["properties"] if key in value}


def session_state_samples():
    definition = "SessionSummaryStateWire"
    schema = wire_schemas()["session-state.schema.json"]["$defs"][definition]
    for case in hub_samples("sessions"):
        for index, row in enumerate(case["input"].get("sessions", [])):
            if "waiting" in row:
                yield definition, f"wire/sessions.json {case['name']}.sessions[{index}]", project(schema, row)


def request_state_samples():
    definitions = wire_schemas()["request-state.schema.json"]["$defs"]
    for kind in ("interactions", "compatibility"):
        for case in hub_samples(kind):
            sample = case["input"]
            where = f"wire/{kind}.json {case['name']}"
            if sample.get("type") == "interaction":
                yield "InteractionRefWire", where, project(definitions["InteractionRefWire"], sample["interaction"])
            elif sample.get("type") == "interaction_resolved":
                yield "InteractionResolvedWire", where, sample
            for index, decision in enumerate(sample.get("decisions", [])):
                yield "DecisionRefWire", f"{where}.decisions[{index}]", project(definitions["DecisionRefWire"], decision)


def core_samples():
    samples = subprocess.check_output(["go", "run", "./internal/proto/wireschema", "-samples"], cwd=ROOT / "server")
    for name, examples in json.loads(samples).items():
        for index, example in enumerate(examples):
            yield name, f"proto.{name} sample {index}", example


SAMPLES = {"core.schema.json": core_samples, "continuity.schema.json": continuity_samples,
           "recents.schema.json": recent_setups, "todo-view.schema.json": todo_views,
           "turn-model.schema.json": turn_model_samples,
           "envelope.schema.json": functools.partial(wire_samples, "envelope"),
           "harness-caps.schema.json": harness_samples, "transcript.schema.json": transcript_samples,
           "session-state.schema.json": session_state_samples, "request-state.schema.json": request_state_samples}


def walk(doc, schema, value, at, reached):
    """The fields value names that schema lacks, at any depth; every definition value reaches goes into reached."""
    if "$ref" in schema:
        name = schema["$ref"].rsplit("/", 1)[1]
        if schema["$ref"].startswith("core.schema.json#"):
            core = wire_schemas()["core.schema.json"]
            return walk(core, core["$defs"][name], value, at, set())
        reached.add(name)
        return walk(doc, doc["$defs"][name], value, at, reached)
    if len(schema.get("oneOf", [])) == 2 and schema["oneOf"][1] == {"type": "null"}:
        return [] if value is None else walk(doc, schema["oneOf"][0], value, at, reached)
    unknown = []
    if isinstance(value, dict) and "properties" in schema:
        for k, v in value.items():
            if k in schema["properties"]:
                unknown += walk(doc, schema["properties"][k], v, f"{at}.{k}", reached)
            else:
                unknown.append(f"{at}.{k}")
    elif isinstance(value, dict):
        for k, v in value.items():
            if isinstance(schema.get("propertyNames"), dict):
                walk(doc, schema["propertyNames"], k, f"{at}.<key>", reached)
            if isinstance(schema.get("additionalProperties"), dict):
                unknown += walk(doc, schema["additionalProperties"], v, f"{at}.{k}", reached)
    elif isinstance(value, list) and isinstance(schema.get("items"), dict):
        for i, v in enumerate(value):
            unknown += walk(doc, schema["items"], v, f"{at}[{i}]", reached)
    return unknown


# ---- hand-written copies ----
# A schema's names are declared only by its generated files, in every language it generates (x-out) and in the ones it
# guards before or instead of generating them (x-guard): its definitions and the names it reserves for later
# (x-reserved). Per schema, so a schema that guards only TypeScript (recents) does not fail on copies in other
# languages that predate the rule.

TS_DECL = r"(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?"
# A type alias, not an inline `type` specifier on its own line in a wrapped import or export (`  type TodoSummary,`).
TS_ALIAS = r"type(?=\s+(?:NAMES)\s*[<=])"
LANGUAGES = {  # language: (suffixes, a declaration of one of NAMES)
    "ts": ((".ts", ".tsx", ".mts", ".cts"),
           r"^[ \t]*" + TS_DECL + r"(?:class|interface|enum|const\s+enum|" + TS_ALIAS + r")\s+(NAMES)\b"),
    "go": ((".go",), r"^[ \t]*type\s+(NAMES)\b"),  # and the specs of a type ( … ) group, below
    "js": ((".js", ".mjs", ".cjs", ".jsx"), r"^[ \t]*(?:export\s+)?(?:const|let|var)\s+(NAMES)\b"),
}
plural = runpy.run_path(str(GENERATOR))["plural"]


def declared(language, text, alt):
    """The names of the alternation alt that text declares a type of, in language."""
    found = [m.group(1) for m in re.finditer(LANGUAGES[language][1].replace("NAMES", alt), text, re.M)]
    if language == "go" and re.search(r"type\s*\(", text):  # few files have a group, and the walk is slow
        group = None  # the indentation of the type ( … ) group we are in: its specs are one tab deeper, fields deeper
        for line in text.splitlines():
            if group is None:
                m = re.match(r"([ \t]*)type\s*\(\s*(?://.*)?$", line)
                group = m.group(1) if m else None
            elif line.startswith(group + ")"):
                group = None
            elif m := re.match(re.escape(group) + r"\t(" + alt + r")\b", line):
                found.append(m.group(1))
    return found


def hand_copies(schemas, read, tracked):
    """(file, name) of every declaration of a wire name outside the generated files. schemas: the wire schemas by file
    name; tracked: the repository's files; read(rel) their text."""
    generated = {rel for doc in schemas.values() for rel in doc["x-out"].values()}
    names = {}  # by language, over all the schemas: each file is read through once
    for doc in schemas.values():
        for language in set(doc["x-out"]) | set(doc.get("x-guard", [])):
            defs = doc["$defs"]
            names.setdefault(language, set()).update(
                [plural(name) for name, schema in defs.items() if schema.get("type") == "string" and "enum" in schema]
                if language == "js" else defs, doc.get("x-reserved", []))
    out = set()
    for language, held in names.items():
        if held:
            alt = "|".join(map(re.escape, sorted(held)))
            for rel in tracked:
                if rel not in generated and rel.endswith(LANGUAGES[language][0]):
                    out.update((rel, name) for name in declared(language, read(rel), alt))
    return sorted(out)


@functools.cache
def wire_schemas():
    return {p.name: json.loads(p.read_text()) for p in sorted(WIRE.glob("*.schema.json"))}


class WireSchema(unittest.TestCase):
    def test_generated_files_are_current(self):
        r = subprocess.run([sys.executable, str(GENERATOR), "--check"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_wire_only_check_agrees_with_full_check(self):
        r = subprocess.run([sys.executable, str(GENERATOR), "--wire-only", "--check"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_every_schema_has_samples(self):
        self.assertEqual({p.name for p in WIRE.glob("*.schema.json")}, set(SAMPLES))

    def test_schema_keywords_are_known(self):
        unknown = set()
        for name, doc in wire_schemas().items():
            unknown |= ext.unknown_keywords(doc, name)
        self.assertEqual(sorted(unknown), [])

    def test_guarded_languages_are_known(self):
        for name, doc in wire_schemas().items():
            self.assertLessEqual(set(doc["x-out"]) | set(doc.get("x-guard", [])), set(LANGUAGES), name)
            self.assertFalse(set(doc.get("x-reserved", [])) & set(doc["$defs"]), f"{name}: reserved and defined")

    def test_samples_are_exactly_the_schema(self):
        for fname, source in SAMPLES.items():
            doc = json.loads((WIRE / fname).read_text())
            v = ext.Validator(wire_schemas())
            count, reached = 0, set()
            for definition, where, sample in source():
                count += 1
                reached.add(definition)
                schema = doc["$defs"][definition]
                errs = v.errors(schema, sample, fname)
                unknown = walk(doc, schema, sample, "$", reached)
                self.assertEqual(errs, [], f"{fname} {where}")
                # This compatibility probe deliberately sends a field no current producer declares.
                future = ["$.items[0].facets.future_facet"] if where == "wire/compatibility.json item_future_facets" else []
                self.assertEqual(unknown, future, f"{fname} {where}: fields the schema lacks")
            self.assertGreater(count, 0, fname)
            self.assertEqual(sorted(set(doc["$defs"]) - reached), [], f"{fname}: definitions no sample reaches")

    def test_state_and_event_fields_have_samples(self):
        covered = {
            "transcript.schema.json": ("ItemsPageWire", "ItemsEventWire", "SessionTextPatch", "SessionTextDeltaWire",
                                       "TurnBoundaryWire"),
            "session-state.schema.json": ("SessionSummaryStateWire",),
            "request-state.schema.json": ("InteractionRefWire", "InteractionResolvedWire", "DecisionRefWire"),
        }
        for file, definitions in covered.items():
            schema = wire_schemas()[file]["$defs"]
            samples = list(SAMPLES[file]())
            for definition in definitions:
                observed = {key for name, _, value in samples if name == definition for key in value}
                self.assertEqual(set(schema[definition]["properties"]), observed, definition)

    def test_summary_ownership_sample_covers_the_state_contract(self):
        populated, cleared = session_wire_input("sessions_summary_ownership")["sessions"]
        state = wire_schemas()["session-state.schema.json"]["$defs"]["SessionSummaryStateWire"]
        self.assertLessEqual(state["properties"].keys(), populated.keys())
        self.assertLessEqual(cleared.keys(), populated.keys())
        self.assertEqual((populated["machine_id"], populated["session_id"]), (cleared["machine_id"], cleared["session_id"]))

    def test_explicit_zero_false_and_omitted_values_stay_distinct(self):
        cleared, = session_wire_input("sessions_summary_cleared")["sessions"]
        self.assertIs(cleared["waiting"], False)
        self.assertEqual(cleared["background_tasks_count"], 0)
        self.assertEqual(cleared["pending_interactions"], 0)
        for key in ("background_count", "running_subagents", "running_workflows", "workflow_progress", "todo", "todo_role"):
            self.assertNotIn(key, cleared)
        requests = {case["name"]: case["input"] for case in hub_samples("interactions")}
        self.assertIs(requests["interaction_folded_decision"]["interaction"]["reversible"], False)
        self.assertIs(requests["interaction_question_decision"]["interaction"]["reversible"], True)
        self.assertNotIn("reversible", requests["interaction_question"]["interaction"])
        self.assertEqual(requests["interaction_resolved"], {"type": "interaction_resolved", "id": "ix_question"})
        events = {case["name"]: case["input"] for case in hub_samples("item_events")}
        self.assertEqual(events["text_patch_snapshot"]["offset"], 0)
        self.assertNotIn("more", events["text_patch_snapshot"])
        self.assertIs(events["text_patch_fragment"]["more"], True)
        self.assertEqual(events["text_patch_clear"]["text"], "")
        self.assertNotIn("turn", events["text_delta_legacy"])
        self.assertNotIn("input_seq", events["turn_ended"])

    @unittest.skipUnless((ROOT / ".git").exists(), "reads the tracked files of a git checkout")
    def test_no_hand_written_copy_returns(self):
        tracked = subprocess.run(["git", "ls-files", "-z"], cwd=ROOT, capture_output=True, text=True,
                                 check=True).stdout.split("\0")
        tracked = [rel for rel in tracked if rel and (ROOT / rel).is_file()]

        @functools.cache
        def read(rel):
            return (ROOT / rel).read_text(errors="ignore")

        schemas = wire_schemas()
        for rel, name in hand_copies(schemas, read, tracked):
            self.fail(f"{rel} declares {name}, which schema/wire generates or reserves")

    def test_hand_copy_guard_reads_each_language(self):
        schemas = {
            "a.schema.json": {"x-out": {"ts": "web/a.ts"}, "$defs": {"Thing": {}}},
            "b.schema.json": {"x-out": {"go": "server/b_gen.go"}, "x-reserved": ["Later"], "$defs": {"Widget": {}}},
            "c.schema.json": {"x-out": {"js": "runtime/c.js"},
                              "$defs": {"State": {"type": "string", "enum": ["active"]}}},
        }
        files = {
            "server/b_gen.go": "type Widget struct {}\n",  # generated
            "server/group.go": "type (\n\tLater struct {\n\t\tWidget Widget\n\t}\n)\n",
            "server/field.go": "type Holder struct {\n\tWidget Widget\n\tLater  string\n}\n",
            "server/local.go": "func f() {\n\ttype Widget int\n}\n",
            "web/thing.ts": "export type Thing = {\n",
            "web/generic.ts": "type Thing<T> =\n  T[]\n",
            "web/import.ts": "import {\n  type Thing,\n  other,\n} from \"./a\";\n",  # a wrapped import uses it
            "web/use.ts": "const x: Thing = y;\n",
            "web/a.ts": "export interface Thing {}\n",  # generated
            "web/notes.md": "struct Widget\n",
            "runtime/c.js": "export const States=Object.freeze([\"active\"]);\n",  # generated
            "runtime/handcopy.mjs": "export const States = [];\n",
            "runtime/use.js": "import { States } from './c.js';\n",
        }
        self.assertEqual(hand_copies(schemas, files.__getitem__, sorted(files)), [
            ("runtime/handcopy.mjs", "States"),
            ("server/group.go", "Later"), ("server/local.go", "Widget"),
            ("web/generic.ts", "Thing"), ("web/thing.ts", "Thing"),
        ])

    def test_empty_strings_are_samples(self):
        # "" is a value, not an absent field: a generated type must write it back (Go omitempty would not).
        setups = [s for _, _, s in recent_setups()]
        self.assertTrue(any(s["launcher"] == "" for s in setups))
        self.assertTrue(any(s["mode"] == "" for s in setups))


if __name__ == "__main__":
    unittest.main()
