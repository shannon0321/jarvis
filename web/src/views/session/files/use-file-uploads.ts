import { useCallback, useEffect, useRef, useState, type ChangeEvent } from "react";
import { credentialOwner, getToken, isAbort } from "../../../lib/api";
import { isNameTaken, opErrorText, uploadToDir, type Conflict, type UploadCredential } from "../../../lib/file-ops";
import type { NameAsk } from "./file-name-conflict";

type UploadState = "queued" | "sending" | "conflict" | "failed" | "done";
export interface Upload {
  id: number;
  file: File;
  dir: string;
  credential: UploadCredential;
  sent: number;
  state: UploadState;
  conflict?: Conflict;
  error?: string;
  ac?: AbortController;
}

/** The panel drains uploads in order and retires them with their credential. */
export function useFileUploads(mid: string, cwd: string, owner: string, onChanged: (dirs: string[]) => void) {
  const [uploads, setUploads] = useState<Upload[]>([]);
  const ownedUploads = uploads.filter((u) => u.credential.owner === owner);
  const active = useRef(new Map<number, AbortController>());
  const nextId = useRef(0);
  const patch = useCallback((id: number, p: Partial<Upload>) => setUploads((us) => us.map((u) => (u.id === id ? { ...u, ...p } : u))), []);
  const enqueue = useCallback((files: File[], dir: string, selectedOwner: string) => {
    const token = getToken();
    if (!files.length || !token || selectedOwner !== credentialOwner()) return;
    const credential = { owner: selectedOwner, token };
    const added = files.map<Upload>((file) => ({ id: ++nextId.current, file, dir, credential, sent: 0, state: "queued" }));
    setUploads((us) => selectedOwner === credentialOwner() ? [...us, ...added] : us);
  }, []);
  const upload = useCallback((files: File[], dir: string) => enqueue(files, dir, owner), [enqueue, owner]);
  useEffect(() => {
    setUploads((us) => us.filter((u) => u.credential.owner === owner));
  }, [owner]);
  const sending = ownedUploads.find((u) => u.state === "sending");
  const next = ownedUploads.find((u) => u.state === "queued");
  useEffect(() => {
    if (sending || !next || next.credential.owner !== credentialOwner() || active.current.has(next.id)) return;
    const ac = new AbortController();
    active.current.set(next.id, ac);
    const current = () => !ac.signal.aborted && next.credential.owner === credentialOwner() && active.current.get(next.id) === ac;
    patch(next.id, { state: "sending", ac, sent: 0, error: undefined });
    uploadToDir(mid, next.file, { dir: next.dir, cwd, credential: next.credential, conflict: next.conflict, signal: ac.signal, onProgress: (sent) => { if (current()) patch(next.id, { sent }); } })
      .then(() => {
        if (!current()) return;
        patch(next.id, { state: "done", sent: next.file.size, ac: undefined });
        onChanged([next.dir]);
      })
      .catch((e) => {
        if (next.credential.owner !== credentialOwner() || active.current.get(next.id) !== ac) return;
        if (isAbort(e)) return setUploads((us) => us.filter((u) => u.id !== next.id)); // cancelled: it goes
        if (!current()) return;
        if (isNameTaken(e) && !next.conflict) return patch(next.id, { state: "conflict", ac: undefined });
        patch(next.id, { state: "failed", error: opErrorText(e), ac: undefined });
      })
      .finally(() => { if (active.current.get(next.id) === ac) active.current.delete(next.id); });
  }, [mid, cwd, sending, next, patch, onChanged]);
  // Keep finished uploads briefly visible in the tray, whatever another one's progress does meanwhile.
  const done = uploads.filter((u) => u.state === "done").length;
  useEffect(() => {
    if (!done) return;
    const id = setTimeout(() => setUploads((us) => us.filter((u) => u.state !== "done")), 1600);
    return () => clearTimeout(id);
  }, [done]);
  useEffect(() => () => {
    active.current.forEach((ac) => ac.abort());
    active.current.clear();
  }, []);

  const conflicted = ownedUploads.filter((u) => u.state === "conflict");
  const uploadAsk: NameAsk | null = conflicted.length
    ? {
        name: conflicted[0].file.name,
        dir: conflicted[0].dir,
        more: conflicted.length - 1,
        answer: (c, all) => {
          if (owner !== credentialOwner()) return;
          const ids = new Set(all ? conflicted.map((u) => u.id) : [conflicted[0].id]);
          setUploads((us) => (c ? us.map((u) => (ids.has(u.id) ? { ...u, state: "queued", conflict: c } : u)) : us.filter((u) => !ids.has(u.id))));
        },
      }
    : null;

  const input = useRef<HTMLInputElement>(null);
  const choice = useRef<{ dir: string; owner: string } | null>(null);
  const choose = useCallback((dir: string) => {
    if (owner !== credentialOwner() || !getToken()) return;
    choice.current = { dir, owner };
    input.current?.click();
  }, [owner]);

  const onChoose = (event: ChangeEvent<HTMLInputElement>) => {
    if (choice.current) enqueue(Array.from(event.target.files ?? []), choice.current.dir, choice.current.owner);
    choice.current = null;
    event.target.value = "";
  };
  const cancel = (upload: Upload) => {
    if (upload.ac) upload.ac.abort();
    else setUploads((items) => items.filter((item) => item.id !== upload.id));
  };
  const retry = (upload: Upload) => {
    if (upload.credential.owner === credentialOwner()) patch(upload.id, { state: "queued", error: undefined });
  };

  return { uploads: ownedUploads, ask: uploadAsk, upload, choose, input, onChoose, cancel, retry };
}
