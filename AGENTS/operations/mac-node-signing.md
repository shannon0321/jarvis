# Keeping a Mac node's privacy permissions across updates

For people who run Agents on their own Mac through its resident node and give that node macOS privacy permissions
(Full Disk Access, Accessibility, Screen Recording, Desktop and Documents folders). There is nothing to set up: the node
signs its builds with a certificate the Mac makes for itself, and a permission given once keeps applying through updates.

## Why permissions went away

macOS privacy permissions (TCC) remember a program by its designated requirement (DR). Go's linker signs darwin builds
ad hoc, with the identifier `a.out`, and such a DR is the one build's `cdhash H"…"`, so every update installed a program
TCC had never seen: permissions stopped applying and macOS asked again, or a prompt waited on a screen nobody looked at.
Signing ad hoc again under a fixed identifier changes only the name. A certificate's signature has a DR made of the
identifier and the certificate, which every build signed the same way meets:

```text
designated => identifier "com.shannon0321.jarvis.persona-node" and certificate leaf = H"<the certificate's SHA-1>"
```

## What the node does

- During installation it makes a **certificate of its own**: self-signed, valid 30 years, with its key in
  `~/.persona/node-signing/` (`key.pem`, `cert.pem`, mode 0600; the data directory, `PERSONA_HOME` moves it). It imports
  both into a keychain there (`signing.keychain-db`), opened with a password made from the key. Nobody is asked anything:
  no password and no trust setting, and the login keychain is not touched. `codesign` finds the key only in a keychain on
  the user's search list, so the node puts this one there while it signs and takes it off again.
- It signs its program under `com.shannon0321.jarvis.persona-node` (`com.shannon0321.jarvis.personad` for a node that runs `personad`), and a
  copy of the live-screen helper (below), with that certificate. A build that already carries a release's certificate
  signature (Developer ID) is left as it is.
- **Allow once.** The first signed build is a new program to macOS: allow it when macOS asks, or in System Settings ›
  Privacy & Security turn `persona-node` off and on again in each list it is in (Full Disk Access too), or remove it and
  add `~/.persona/bin/persona-node` again. From then on updates keep the permissions.
- **Keep the folder.** Deleting `~/.persona/node-signing` makes a new certificate, and macOS asks for everything again.

While a prompt waits, the node refuses a start, a send or `task_plan`'s folder check with `folder_unreadable` after 5 s.

## The price

The key is a file, and the keychain asks nobody. **Any program that runs as your user can sign a program with this
certificate under the node's identifier, and take the permissions given to the node, Full Disk Access included.** A
certificate of your own that `codesign` may use without asking (Always Allow) has the same price. Builds that are only
ad hoc give nothing away and keep nothing: `{"off": true}` (below) chooses that.

## Check it

```sh
codesign -dv ~/.persona/bin/persona-node      # Identifier=com.shannon0321.jarvis.persona-node, no Signature=adhoc
codesign -d -r- ~/.persona/bin/persona-node   # designated => identifier "com.shannon0321.jarvis.persona-node" and certificate leaf = H"…"
grep 'node signing' ~/.persona/node-attach.log
```

## Your own certificate, or none

`~/.persona/node-signing.json` comes before the Mac's own certificate:

```json
{"identity": "Apple Development: me@example.com (ABCDE12345)"}
```

- `identity` is the name exactly as `security find-identity -v -p codesigning` prints it between the quotes, or its
  40-digit SHA-1; `identifier` is optional (default `com.shannon0321.jarvis.<program>`). The certificate's key is in the login
  keychain (Xcode › Settings › Accounts › Manage Certificates makes an Apple Development one for any Apple ID). Let
  `codesign` use it once, in Terminal, and answer the dialog with **Always Allow**, so the keychain never holds the node
  up: `cp /usr/bin/true /tmp/sign-check && codesign -f -s "<certificate name>" /tmp/sign-check`.
- `{"off": true}` signs nothing: builds run with the signature they come with.

The node reads the setting on each install. A certificate or identifier change needs a fresh launch from the signed
file. With `off`, the program stays signed until the next update replaces it.

## When the node signs

A named certificate needs the login keychain. Install it in the login session. Over SSH, `codesign` can fail with
`errSecInternalComponent`.

- **Before first launch.** Persona Link and the launchd installer ask a supporting node to sign itself before
  bootstrap. macOS may retain the original responsible process identity across an in-place exec. The host signs
  external installs. The supervisor only launches runners from an image that satisfies the signing policy.

- **An update over the node RPC** (Redeploy of a computer connected through Persona Link): once the upload's size,
  sha256, build info and self-check pass, the node signs a copy, checks it and verifies the installed program's
  designated requirement against it. Confirmation and rollback use the signed file's sha256. The upload stays as it came until the swap, so a retried commit
  checks it against the hub's sha256 again.
- **External deployment.** The SSH installer and `scripts/deploy/deploy.sh` ask a supporting Mac node to sign and
  check the staged file against its predecessor before replacement. For a manual copy or older installer the resident
  node signs its program at start and before a reload when the file does not meet the setting. A signed, checked copy
  replaces the file only while the file is still the build it was copied from, and the node then runs the signed file
  (an exec: same process). An update awaiting confirmation is left alone, and signed once the hub confirms it when the node
  that installed it did not sign (an older build): the node then reloads into the signed file.
- **Nothing else compares the program's bytes.** The hub, its deploy scripts and Redeploy compare versions
  (`personad version`, `node.info`), which signing does not change; persona-link copies a program only where there is
  none.
- **A signing failure stops the update before the swap.** The installed program stays in place. Check the update error
  and `node signing` in the attach log. Correct the certificate or Keychain access and retry the update.
  A reload hint (`SIGHUP`) asks the service to recheck the same signed file after a repair.

## Diagnosing repeated requests

Check the program named by `launchctl print gui/$(id -u)/com.persona.node`. A spare `personad` can have a different
version and signature. Zero valid identities in `security find-identity -v -p codesigning` is normal with the private
keychain. The node does not need a new certificate or a system trust change.

When the responsible identifier in the macOS privacy log differs from the signed program's, compare the service's
`lsof -a -p <pid> -d txt` inode with `stat -f %i <program>`. Matching inodes show the service already runs that file.
A hot update preserves the PID and can retain the earlier attribution. After an intentional identity change, arrange
one controlled fresh launch of the signed agent with the owner's approval. Allow only the requested resources.
Routine updates with the same requirement need no service restart.

The node of the hub's own Mac runs under the hub's or the manager's agent, and macOS holds it to that agent's program;
this does not sign those programs, nor the Persona Link app.

**The live-screen video helper (Persona Screen).** Its Screen Recording grant is its own, so signing the node alone would
not keep it. The node runs its own copy, `~/.persona/bin/Persona Screen.app`, signed with the node's certificate under
the helper's bundle id (`<link id>.screen`). It copies and signs again only when Persona Link installs a different helper,
and checks the copy meets the requirement before it replaces the old one. It never re-signs the helper inside
Persona Link.app, since that would break the app's own seal. A helper with a release's signature runs where it is, and
when signing fails the installed one runs, as the node's own program does. The first signed copy is a new program to
macOS: allow **Persona Screen** under Screen & System Audio Recording once more (the node asks macOS for it the first time
the live screen is opened).

## Builds

`scripts/deploy/deploy.sh`, when run on a Mac, signs its Darwin builds ad hoc again as
`com.shannon0321.jarvis.<program>` instead of `a.out`. That gives the builds a readable name and nothing more: their DR is still the
cdhash. Builds made elsewhere (the Docker image) keep `a.out`.
