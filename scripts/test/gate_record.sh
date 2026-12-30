#!/bin/sh
# The record of a passed release gate: the ref refs/release-gate/<tree>, named after the tree of the code that passed.
# Every worktree of a clone shares its refs, and no branch push takes this one along. It stands for the code and not for a
# commit: the same files under another message keep it, and any other content needs a gate of its own.
# Usage: sh scripts/test/gate_record.sh tree            print the checkout's tree; fails when it has uncommitted changes
#        sh scripts/test/gate_record.sh write <tree> <commit>   record a full pass on the expected clean checkout
#        sh scripts/test/gate_record.sh check-failures <commit>  reject unresolved full failures, no local pass required
#        sh scripts/test/gate_record.sh check <commit>  fails, and says what to run, when that code has no passing run
#        sh scripts/test/gate_record.sh switch <version of a program> <version that serves>
#                                                       check for the commit a hub's program was built from, except that
#                                                       going back needs no record: what serves contains that commit
#        sh scripts/test/gate_record.sh sign <commit> fast|full <receipt.json>
#        sh scripts/test/gate_record.sh verify <commit> fast|full <installed SSH allowed signers>
set -eu
record_failure() {
    # Failure supersedes the old pass, even if it came from a different commit of the same tree.
    tree=$(git rev-parse --verify "$1^{tree}")
    repairs=$(git for-each-ref --format='%(refname)' "refs/release-gate-repaired/$tree")
    {
        echo "delete refs/release-gate/$tree"
        for ref in $repairs; do echo "delete $ref"; done
        echo "update refs/release-gate-failed/$tree $1"
    } | git update-ref --stdin
}

case "${1:-}" in
tree)
    changes=$(git status --porcelain --untracked-files=normal) # on its own, so that a git that fails ends it here
    if [ -n "$changes" ]; then
        echo "release gate: the checkout has uncommitted changes, so its code has no tree to go by:" >&2
        printf '%s\n' "$changes" | sed -n '1,20s/^/    /p; 21s/.*/    .../p' >&2
        echo "Commit them, or take away what does not belong there." >&2
        exit 1
    fi
    git rev-parse --verify 'HEAD^{tree}'
    ;;
queue)
    # Prepare a detached tree before accepting fast evidence. The child owns the log lock
    # from launch through completion. An interrupted worker cannot leave a usable pass.
    commit=$2 base=$3
    tree=$(git rev-parse "$commit^{tree}")
    sh "$0" check-failures "$commit"
    common=$(git rev-parse --path-format=absolute --git-common-dir)
    jobs=$common/release-gate-jobs
    mkdir -p "$jobs"
    python3 -I - "$commit" "$tree" "$base" "$jobs" <<'PY'
import fcntl, os, subprocess, sys, tempfile
from pathlib import Path

commit, tree, base, jobs = sys.argv[1:]
log = Path(jobs, commit + ".log")
with log.open("a") as output:
    fcntl.flock(output, fcntl.LOCK_EX | fcntl.LOCK_NB)
    checkout = tempfile.mkdtemp(prefix="full-", dir=jobs)
    subprocess.run(["git", "worktree", "add", "--quiet", "--detach", checkout, commit], check=True)
    env = os.environ.copy()
    env.pop("PERSONA_TEST_GATE_HELD", None)
    subprocess.run(["git", "update-ref", "refs/release-gate-fast/" + commit, base], check=True)
    subprocess.Popen(["sh", "scripts/test/gate_record.sh", "complete", commit, tree, base], cwd=checkout, env=env,
                     start_new_session=True, stdin=subprocess.DEVNULL, stdout=output, stderr=output)
    print(f"release-gate: fast passed for {tree}, full log: {log}")
PY
    ;;
complete)
    commit=$2 tree=$3 base=$4
    common=$(git rev-parse --path-format=absolute --git-common-dir)
    work=$PWD
    complete() {
        status=$?
        if [ "$status" != 0 ]; then
            record_failure "$commit"
            echo "release-gate: full verification failed for $tree (exit $status)" >&2
        fi
        git update-ref -d "refs/release-gate-fast/$commit" "$base"
        cd "$common"
        git worktree remove "$work"
    }
    trap complete EXIT
    python3 -m venv --without-pip .venv
    printf '*\n' > .venv/.gitignore
    . .venv/bin/activate
    (cd web && npm ci --prefer-offline --no-audit --no-fund)
    [ "$(git rev-parse HEAD)" = "$commit" ] && [ "$(sh "$0" tree)" = "$tree" ] || exit 1
    sh scripts/test/release-gate.sh --mode full --expect "$commit" "$tree" "$base"
    ;;
fail)
    record_failure "$2"
    ;;
check-failures|write)
    # A correction clears an ancestor failure only on the lineage that contains the correction.
    if [ "$1" = write ]; then
        commit=$3
        tree=$(git rev-parse --verify "$commit^{tree}")
        [ "$tree" = "$2" ] && [ "$(sh "$0" tree)" = "$tree" ] || exit 1
    else
        commit=$(git rev-parse --verify --end-of-options "$2^{commit}")
        tree=$(git rev-parse "$commit^{tree}")
    fi
    failures=$(git for-each-ref --format='%(refname:strip=2)' refs/release-gate-failed)
    repairs=
    if [ -n "$failures" ]; then
        history=$(git log --format='%T' "$commit")
        for failed in $failures; do
            printf '%s\n' "$history" | grep -Fxq "$failed" || continue
            if [ "$failed" != "$tree" ]; then
                fix=$(git for-each-ref --merged="$commit" --count=1 --format='%(objectname)' \
                    "refs/release-gate-repaired/$failed")
                [ -z "$fix" ] || continue
                repairs="$repairs $failed"
            fi
            if [ "$1" = check-failures ]; then
                echo "release gate: unresolved full failure for tree $failed" >&2
                exit 1
            fi
        done
    fi
    if [ "$1" = write ]; then
        {
            echo "verify HEAD $commit"
            echo "update refs/release-gate/$tree $tree"
            echo "delete refs/release-gate-failed/$tree"
            for failed in $repairs; do echo "update refs/release-gate-repaired/$failed/$commit $commit"; done
        } | git update-ref --stdin
    fi
    ;;
check)
    commit=$(git rev-parse --verify --end-of-options "$2^{commit}")
    tree=$(git rev-parse "$commit^{tree}")
    sh "$0" check-failures "$commit"
    if git show-ref --verify --quiet "refs/release-gate/$tree"; then exit 0; fi
    if base=$(git rev-parse --quiet --verify "refs/release-gate-fast/$commit") &&
       git merge-base --is-ancestor "$base" "${3:-$commit}" &&
       git merge-base --is-ancestor "${3:-$commit}" "$commit"; then
        log=$(git rev-parse --git-common-dir)/release-gate-jobs/$commit.log
        if python3 -I - "$log" <<'PYTHON'
import fcntl, sys
with open(sys.argv[1]) as log:
    try:
        fcntl.flock(log, fcntl.LOCK_SH | fcntl.LOCK_NB)
    except BlockingIOError:
        sys.exit(0)
sys.exit("release gate: full worker stopped without a verdict")
PYTHON
        then exit 0; fi
    fi
    if ! git show-ref --verify --quiet "refs/release-gate/$tree"; then
        echo "release gate: no passing run for the code of $(git rev-parse --short "$2"). On a clean checkout of it run:" >&2
        echo "    sh scripts/test/release-gate.sh" >&2
        exit 1
    fi
    ;;
sign|verify)
    # Optional publisher attestations. Consumers and ordinary gate checks require no signing setup.
    python3 -I - "$0" "$@" <<'PY'
import datetime, json, re, subprocess, sys
from pathlib import Path

script, action, rev, level, argument = sys.argv[1:]


def git(*args):
    return subprocess.check_output(["git", *args], text=True).strip()


def unique(items):
    if len(dict(items)) != len(items):
        sys.exit("duplicate receipt key")
    return dict(items)


def require(condition):
    if not condition:
        sys.exit("invalid signed gate receipt")


require(level in ("fast", "full"))
commit = git("rev-parse", "--verify", "--end-of-options", rev + "^{commit}")
tree = git("rev-parse", commit + "^{tree}")
policy = git("rev-parse", commit + ":scripts/deploy/source-policy.json")
if action == "verify" and level == "fast" and subprocess.run(
        ["git", "show-ref", "--verify", "--quiet", f"refs/tags/gate/v1/{commit}/full"]).returncode == 0:
    level = "full"
name = f"gate/v1/{commit}/{level}"
if action == "sign":
    require(commit == git("rev-parse", "HEAD") and not git("status", "--porcelain", "--untracked-files=normal"))
    raw = Path(argument).read_text(encoding="utf-8")
else:
    oid = git("rev-parse", "--verify", "refs/tags/" + name)
    require(git("cat-file", "-t", oid) == "tag")
    subprocess.run(["git", "-c", "gpg.ssh.allowedSignersFile=" + str(Path(argument).resolve()),
                    "verify-tag", oid], check=True)
    header, body = git("cat-file", "tag", oid).split("\n\n", 1)
    require(header.splitlines()[:3] == ["object " + commit, "type commit", "tag " + name])
    raw, marker, signature = body.partition("-----BEGIN SSH SIGNATURE-----")
    require(marker and raw.endswith("\n") and signature.endswith("-----END SSH SIGNATURE-----"))

data = json.loads(raw, object_pairs_hook=unique, parse_constant=lambda _: sys.exit("invalid JSON number"))
require(isinstance(data, dict) and set(data) == {
    "format", "project", "version", "tree", "base", "policy_blob", "changed_layers", "targets", "gate_receipt"
})
require(type(data["format"]) is int and data["format"] == 1)
require(data["project"] == Path("github.com/shannon0321/jarvis").name)
require((data["version"], data["tree"], data["policy_blob"]) == (commit, tree, policy))
base = data["base"]
require(isinstance(base, str) and re.fullmatch("[a-f0-9]{40}", base))
git("merge-base", "--is-ancestor", base, commit)
layers = data["changed_layers"]
require(isinstance(layers, list) and all(isinstance(layer, str) for layer in layers) and
        layers == sorted(set(layers)) and set(layers) <= {"web", "server", "node"})
targets = data["targets"]
require(isinstance(targets, dict) and set(targets) == {"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"})
gate = data["gate_receipt"]
require(isinstance(gate, dict) and set(gate) == {"level", "result", "scope_sha256", "toolchain_sha256", "finished_at"})
require(gate["level"] == level and (gate["result"] == "pass" or level == "full" and gate["result"] == "fail"))
stamp = gate["finished_at"]
require(isinstance(stamp, str) and re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", stamp))
datetime.datetime.strptime(stamp, "%Y-%m-%dT%H:%M:%SZ")
keys = [gate["scope_sha256"], gate["toolchain_sha256"]]
for roles in targets.values():
    require(isinstance(roles, dict) and set(roles) == {"web", "hub", "manager", "node", "link", "personad"})
    keys.extend(roles.values())
require(all(isinstance(key, str) and re.fullmatch("[0-9a-f]{64}", key) for key in keys))
require(len({roles["web"] for roles in targets.values()}) == 1)
if action == "sign":
    if gate["result"] == "fail":
        require(git("rev-parse", "refs/release-gate-failed/" + tree) == commit)
    else:
        subprocess.run(["sh", script, "check", commit], check=True)
        if level == "fast":
            require(git("rev-parse", "refs/release-gate-fast/" + commit) == base)
        else:
            require(git("rev-parse", "refs/release-gate/" + tree) == tree)
    sys.path.insert(0, str(Path(script).resolve().parents[1] / "deploy"))
    from layer_inputs import input_report
    require(input_report(".", commit, base) == {"targets": targets, "changed_layers": layers})
    subprocess.run(["git", "-c", "gpg.format=ssh", "tag", "-s", "--cleanup=verbatim", "-F", "-", name, commit],
                   text=True, input=json.dumps(data, separators=(",", ":")) + "\n", check=True)
else:
    require(gate["result"] == "pass")
    subprocess.run(["sh", script, "check-failures", commit], check=True)
    print(raw, end="")
PY
    ;;
switch)
    # A build's version is what git describe says of its commit, then the build time (deploy.sh).
    if ! commit=$(git rev-parse --verify --quiet "${2%-*}^{commit}"); then
        echo "release gate: the program is of build ${2:-(it does not say)}, which names no commit of this clone" >&2
        exit 1
    fi
    if serving=$(git rev-parse --verify --quiet "${3%-*}^{commit}") && git merge-base --is-ancestor "$commit" "$serving"; then
        exit 0
    fi
    sh "$0" check "$commit"
    ;;
*)
    echo "usage: gate_record.sh tree | write <tree> | check <commit> | switch <version> <serving version>" >&2
    exit 2
    ;;
esac
