#!/usr/bin/env python3
"""Prepare and atomically exchange Web bundles while retaining two generations of hashed assets."""
import argparse
import ctypes
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import sys

MANIFEST = ".vite/manifest.json"
GENERATION = ".web-generation.json"
BROTLI = ".vite/brotli.json"
HISTORY = ".asset-generations.json"
HASHED = re.compile(r"(?:admin/)?assets/[\w.-]+-[\w-]{8,}\.[\w]+", re.ASCII)
KEEP = 3


def inventory(directory):
    # Vite's worker output is not always registered in the main manifest.
    return {path.relative_to(directory).as_posix() for sub in ("assets", "admin/assets")
            for path in (directory / sub).glob("*") if path.is_file()
            and HASHED.fullmatch(path.relative_to(directory).as_posix())}


def history(directory):
    record = directory / HISTORY
    if record.is_file():
        generations = json.loads(record.read_text())
        if (not isinstance(generations, list) or not 1 <= len(generations) <= KEEP or
                any(not isinstance(generation, list) or
                    any(not isinstance(name, str) or not HASHED.fullmatch(name) for name in generation)
                    for generation in generations)):
            raise ValueError("invalid retained Web asset inventory")
        return [set(generation) for generation in generations]
    if directory.is_dir():
        # The first deployment also protects tabs that loaded a bundle built before Vite manifests were published.
        return [inventory(directory)]
    return []


def manifest_assets(directory):
    manifest = json.loads((directory / MANIFEST).read_text())
    if not isinstance(manifest, dict) or not manifest.get("index.html", {}).get("isEntry"):
        raise ValueError("missing Web entry in Vite manifest")
    assets = set()
    for entry in manifest.values():
        for dependency in entry.get("imports", []) + entry.get("dynamicImports", []):
            if dependency not in manifest:
                raise ValueError(f"missing Vite dependency: {dependency}")
        for name in [entry["file"], *entry.get("css", []), *entry.get("assets", [])]:
            if name != "sw.js" and not HASHED.fullmatch(name):
                raise ValueError(f"unexpected Vite asset name: {name}")
            if not (directory / name).is_file():
                raise ValueError(f"missing Vite asset: {name}")
            if name != "sw.js":
                assets.add(name)
    return assets | inventory(directory)


def digest(path):
    return sha256(path.read_bytes()).hexdigest()


def generation_digests(directory):
    index = (directory / "index.html").read_bytes()
    manifest = directory / MANIFEST
    if manifest.is_file():
        entry = json.loads(manifest.read_bytes())["index.html"]["file"]
        if not HASHED.fullmatch(entry) or not entry.startswith("assets/") or f'src="./{entry}"'.encode() not in index:
            raise ValueError("Web shell does not load its manifest entry")
    else:
        # A pre-manifest predecessor identifies the entry in the shell itself.
        match = re.search(rb"""<script\b[^>]*\bsrc=["']\.?/(assets/[\w.-]+\.js)["']""", index)
        if not match:
            raise ValueError("missing legacy Web entry")
        entry = match[1].decode()
    return {"index": sha256(index).hexdigest(), "manifest": digest(manifest) if manifest.is_file() else "",
            "entry": digest(directory / entry)}


def sidecars(directory):
    marker = directory / GENERATION
    if marker.exists():
        return json.loads(marker.read_bytes()).get("brotli", {})
    record = directory / BROTLI
    return json.loads(record.read_bytes()) if record.is_file() else {}


def prepare(live, dist, staged, former=False, *, reverse=None):
    # A former live bundle also holds the assets of the ones before it: the first generation on record is its own.
    current = history(dist)[0] if former else manifest_assets(dist)
    generations = [current]
    for generation in history(live):
        # Reinstalling the current bundle does not age out a prior generation.
        if generation not in generations:
            generations.append(generation)
        if len(generations) == KEEP:
            break
    # Only copy retained files selected for this direction. A former tree may
    # still contain assets from a fourth, expired generation.
    retained = set.union(*generations)
    shutil.copytree(dist, staged)
    if former:
        for name in inventory(staged) - retained:
            (staged / name).unlink()
            (staged / (name + ".br")).unlink(missing_ok=True)
    for directory in ("assets", "admin/assets"):
        (staged / directory).mkdir(parents=True, exist_ok=True)
    copies = {}
    for source, names in ((dist, current), (live, retained - current)):
        expected = sidecars(source)
        for name in names:
            if source == live:
                shutil.copy2(source / name, staged / name)
            copy = staged / (name + ".br")
            if name not in expected:
                # Old publishers did not authenticate compressed copies. Their
                # retained tabs can still load the verified plain file.
                copy.unlink(missing_ok=True)
                continue
            if source == live:
                shutil.copy2(source / (name + ".br"), copy)
            if [digest(staged / name), digest(copy)] != expected[name]:
                raise ValueError(f"Web Brotli digest mismatch: {name}")
            copies[name] = expected[name]
    # Embedded-only installations retain assets without a disk shell.
    marker = staged / GENERATION
    if (staged / "index.html").exists() or (staged / MANIFEST).exists() or marker.exists():
        record = generation_digests(staged)
        if marker.exists():
            previous = json.loads(marker.read_bytes())
            if any(previous.get(key) != value for key, value in record.items()):
                raise ValueError("Web generation digest mismatch")
        marker.write_text(json.dumps({**record, "brotli": copies}, sort_keys=True) + "\n")
    (staged / HISTORY).write_text(json.dumps([sorted(generation) for generation in generations]) + "\n")
    if reverse is not None and live.is_dir():
        prepare(staged, live, reverse, former=True)


def switch(live, staged):
    # Ownership outlives the active directory. Only the tree being exchanged
    # carries generation identity, so the switch needs no second pointer.
    managed = live.with_name(f".{live.name}-managed")
    has_record = (staged / GENERATION).is_file()
    if not has_record and any((staged / path).exists() for path in ("index.html", "admin/index.html", MANIFEST)):
        raise ValueError("missing Web generation record for staged shell")
    exchange(live, staged)
    if has_record:
        if not managed.exists():
            managed.touch()
    else:
        managed.unlink(missing_ok=True)


def exchange(live, staged):
    if not live.exists():
        os.replace(staged, live)
        return
    if not staged.exists():  # what goes back is that there was none
        os.replace(live, staged)
        return
    # Exchange complete directories: requests can always open a shell and any retained asset.
    libc = ctypes.CDLL(None, use_errno=True)
    if sys.platform == "darwin":
        result = libc.renamex_np(os.fsencode(staged), os.fsencode(live), 2)  # RENAME_SWAP
    elif sys.platform == "linux":
        result = libc.renameat2(-100, os.fsencode(staged), -100, os.fsencode(live), 2)  # AT_FDCWD, RENAME_EXCHANGE
    else:
        raise OSError("atomic Web directory exchange is unsupported on this platform")
    if result:
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error), str(live))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("live", type=Path)
    parser.add_argument("dist", type=Path)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--stage", type=Path, help="prepare dist there, inside a directory on the live one's filesystem")
    action.add_argument("--switch", action="store_true", help="exchange the live directory and dist, a prepared bundle")
    parser.add_argument("--reverse", type=Path, help="pre-stage the live shell with the candidate assets for rollback")
    parser.add_argument("--former", action="store_true", help="dist is no build but a bundle that was live before")
    args = parser.parse_args()
    if args.switch:
        switch(args.live, args.dist)
    else:
        prepare(args.live, args.dist, args.stage, args.former, reverse=args.reverse)


if __name__ == "__main__":
    main()
