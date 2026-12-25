import { describe, expect, it } from "vitest";
import type { GitFile } from "./files";
import { gitMark, type GitStatus } from "./git-files";
import { gitMarkIndex, markFor } from "./git-marks";

const f = (path: string, index: string, worktree: string, orig_path?: string): GitFile => ({ path, index, worktree, added: 0, deleted: 0, ...(orig_path ? { orig_path } : {}) });

// Status order matters for folders: the first change inside one gives its letter.
const changes: GitFile[] = [
  f("Sources/Lib/new.ts", "A", "."),
  f("Sources/App/main.swift", "M", "M"), // staged and unstaged
  f("Sources/App/View.swift", ".", "M"),
  f("Sources/conflict.c", "U", "U"),
  f("Sources2/notes.md", "?", "?"), // a sibling whose name starts with "Sources"
  f("New/name.ts", "R", ".", "Old/name.ts"),
  f("gone/x.txt", "D", "."),
  f("build/", "?", "?"), // an untracked folder Git reports as one entry
  f("README.md", ".", "M"),
  f("dup.txt", "M", "."),
  f("dup.txt", ".", "D"), // a second entry for the same path: the first one wins, as in gitMark
  f("my dir/a b.txt", "?", "?"),
  f("a/b/c/d/e.txt", ".", "T"),
];

const repo: GitStatus = { is_repo: true, root: "/u/w", files: changes, commits: [] };

describe("git-marks", () => {
  it("matches the first change of each file or folder, including renames, conflicts and duplicates", () => {
    const letters = (lookup: typeof gitMark, paths: string[], dir: boolean) =>
      Object.fromEntries(paths.map((path) => [path, lookup(repo, "/u/w/" + path, dir)]));
    const files = {
      "Sources/Lib/new.ts": "A", "Sources/App/main.swift": "M", "Sources/App/View.swift": "M",
      "Sources/conflict.c": "!", "Sources2/notes.md": "U", "New/name.ts": "R", "Old/name.ts": null,
      "gone/x.txt": "D", "build/": null, build: null, "build/x": null, "README.md": "M", "dup.txt": "M",
      "my dir/a b.txt": "U", "a/b/c/d/e.txt": "T", "Sources/App/main": null, Sources: null,
    };
    const folders = {
      Sources: "A", "Sources/": "A", "Sources/App": "M", "Sources/Lib": "A", Source: null, Sources2: "U",
      Old: null, New: "R", gone: "D", build: "U", "build/": "U", "my dir": "U", "a/b/c": "T",
      "README.md": null, Missing: null,
    };
    expect(letters(gitMark, Object.keys(files), false)).toEqual(files);
    expect(letters(markFor, Object.keys(files), false)).toEqual(files);
    expect(letters(gitMark, Object.keys(folders), true)).toEqual(folders);
    expect(letters(markFor, Object.keys(folders), true)).toEqual(folders);
  });

  it.each(["/u/w", "/u/w/", "/"])("resolves paths below %s and leaves the root unmarked", (root) => {
    const status = { ...repo, root };
    const prefix = root.replace(/\/$/, "");
    expect(markFor(status, prefix + "/Sources/Lib/new.ts", false)).toBe("A");
    expect(markFor(status, prefix + "/Sources/App/", true)).toBe("M");
    expect(markFor(status, root, true)).toBeNull();
    expect(markFor(status, prefix + "2/Sources", true)).toBeNull();
    expect(markFor(status, "/elsewhere/Sources", true)).toBeNull();
    expect(markFor(status, "", false)).toBeNull();
  });

  it("leaves changed paths unmarked without a usable repository status", () => {
    const file = "/u/w/README.md";
    expect(markFor(undefined, file, false)).toBeNull();
    expect(markFor(null, file, false)).toBeNull();
    expect(markFor({ ...repo, is_repo: false }, file, false)).toBeNull();
    expect(markFor({ ...repo, root: undefined }, file, false)).toBeNull();
    expect(markFor({ ...repo, files: [] }, file, false)).toBeNull();
  });

  it("indexes each status once and rebuilds on refetch", () => {
    let reads = 0;
    const counted = (files: GitFile[]): GitStatus => ({
      ...repo,
      files: new Proxy(files, {
        get(target, key, receiver) {
          if (typeof key === "string" && /^\d+$/.test(key)) reads++;
          return Reflect.get(target, key, receiver);
        },
      }),
    });
    const status = counted(changes);
    expect(markFor(status, "/u/w/missing", false)).toBeNull();
    expect(reads).toBe(changes.length);
    reads = 0;
    expect(markFor(status, "/u/w/missing", true)).toBeNull();
    expect(markFor(status, "/u/w/Sources", true)).toBe("A");
    expect(markFor(status, "/u/w/README.md", false)).toBe("M");
    expect(reads).toBe(0);

    const next = counted(changes.slice(1));
    expect(markFor(next, "/u/w/Sources/Lib/new.ts", false)).toBeNull();
    expect(markFor(next, "/u/w/Sources", true)).toBe("M");
    expect(gitMarkIndex(next)).not.toBe(gitMarkIndex(status));
    expect(reads).toBe(changes.length - 1);
  });
});
