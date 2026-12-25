#!/usr/bin/env python3
"""Prepare and atomically exchange Web bundles while retaining two generations of hashed assets."""
import argparse
import ctypes
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile

MANIFEST = ".vite/manifest.json"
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


def prepare(live, dist, staged):
    current = manifest_assets(dist)
    generations = [current]
    for generation in history(live):
        # Reinstalling the current bundle does not age out a prior generation.
        if generation not in generations:
            generations.append(generation)
        if len(generations) == KEEP:
            break
    shutil.copytree(dist, staged)
    for directory in ("assets", "admin/assets"):
        (staged / directory).mkdir(parents=True, exist_ok=True)
    for name in set.union(*generations) - current:
        target = staged / name
        shutil.copy2(live / name, target)
    (staged / HISTORY).write_text(json.dumps([sorted(generation) for generation in generations]) + "\n")


def switch(live, staged):
    if not live.exists():
        os.replace(staged, live)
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
    parser.add_argument("--stage", type=Path, help="prepare only, inside a directory on the same filesystem")
    parser.add_argument("--switch", action="store_true", help="exchange the live directory and the prepared bundle")
    args = parser.parse_args()
    if args.switch:
        switch(args.live, args.dist)
    elif args.stage:
        prepare(args.live, args.dist, args.stage)
    else:
        with tempfile.TemporaryDirectory(dir=args.live.parent, prefix=".web-publish-") as temp:
            staged = Path(temp) / "web"
            prepare(args.live, args.dist, staged)
            switch(args.live, staged)


if __name__ == "__main__":
    main()
