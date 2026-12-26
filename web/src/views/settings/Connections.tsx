// Settings › External assistants: one line each, however many there are. Those whose card changed wait first and apart,
// the others go in pages, the disabled ones are folded away; a press opens how one is reached.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { prefillPersona } from "../../lib/outbox";
import { navigate } from "../../lib/router";
import { a2aErrorText, approveA2ACard, listPeers, pendingReview, updateA2APeer } from "../../lib/peer-a2a";
import type { A2APeer } from "../../lib/types";
import { Button, IconButton, Loading, Menu, toast } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { lazyDialog } from "../../ui/LazyOverlay";
import { SearchField } from "../../ui/SearchField";
import { A2APairingRequests } from "./A2APairingRequests";
import { A2APeerCard } from "./A2APeerCard";
import { FoldGroup, Group, MANY, NoMatch, PagedList, SettingsHint } from "./SettingsParts";

const AddStandardAgent = lazyDialog(() => import("./A2AAddStandardDialog").then((m) => m.A2AAddStandardDialog));
const AddLeaseAgent = lazyDialog(() => import("./A2AAddLeaseDialog").then((m) => m.A2AAddLeaseDialog));

export function Connections({ focus }: { focus: string | null }) {
  const [peers, setPeers] = useState<A2APeer[] | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const [dialog, setDialog] = useState<"standard" | "lease" | A2APeer | null>(null);
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState("");
  const [showOff, setShowOff] = useState(false);
  const asked = useRef(0);
  const load = useCallback(async () => {
    const n = ++asked.current;
    try {
      const { peers } = await listPeers();
      if (asked.current === n) {
        setPeers(peers);
        setError("");
      }
    } catch (e) {
      if (asked.current === n) setError(errorText(e));
    }
  }, []);
  useEffect(() => {
    void load();
    return () => { asked.current++; };
  }, [load]);

  // a link that names a peer opens its row, and the fold that holds a disabled one, once
  const selected = peers?.find((p) => p.id === focus);
  const [landed, setLanded] = useState("");
  if (selected && landed !== selected.id) {
    setLanded(selected.id);
    setOpen(selected.id);
    if (!selected.enabled) setShowOff(true);
  }
  const box = useRef<HTMLElement>(null);
  const target = selected?.id;
  useEffect(() => {
    if (!target) return;
    const row = [...box.current!.querySelectorAll("[data-a2a-peer]")].find((el) => el.getAttribute("data-a2a-peer") === target);
    row?.scrollIntoView?.({ block: "center" });
  }, [target]);

  const changePeer = async (peer: A2APeer, action: "approve" | "disable" | "enable") => {
    setBusy(`${action}:${peer.id}`);
    try {
      const next = action === "approve" ? await approveA2ACard(peer.id, peer.card_sha256 ?? "") : await updateA2APeer(peer.id, { enabled: action === "enable" });
      setPeers((list) => list?.map((x) => (x.id === next.id ? next : x)) ?? null);
      if (action === "approve") toast(t("outbox.a2a_review_approved"), "ok");
      // disabling is taken back where it was done
      if (action === "disable") toast(t("outbox.a2a_peer_disabled_done"), "ok", { label: t("outbox.a2a_undo"), run: () => void changePeer(next, "enable") });
    } catch (e) {
      toast(a2aErrorText(e), "error");
      void load();
    } finally {
      setBusy("");
    }
  };

  const closed = () => setDialog(null);
  const all = peers ?? [];
  const waiting = all.filter((p) => p.enabled && pendingReview(p));
  const active = all.filter((p) => p.enabled && !pendingReview(p));
  const off = all.filter((p) => !p.enabled);
  const searchable = waiting.length + active.length >= MANY;
  const needle = searchable ? query.trim().toLowerCase() : "";
  const holds = (p: A2APeer) => [p.name || p.id, p.description ?? "", ...(p.skills ?? []).map((s) => s.name)]
    .some((text) => text.toLowerCase().includes(needle));
  const shownWaiting = needle ? waiting.filter(holds) : waiting;
  const shownActive = needle ? active.filter(holds) : active;

  const list = (items: A2APeer[]) => (
    <PagedList key={`${needle}\n${focus ?? ""}`} items={items} start={items.findIndex((p) => p.id === focus)}
      status={(page, pages) => t("outbox.a2a_page_status", { page, pages, count: items.length })}>
      {(p) => <A2APeerCard key={p.id} peer={p} open={open === p.id} focused={p.id === focus} busy={busy}
        onToggle={() => setOpen((was) => (was === p.id ? "" : p.id))}
        onApprove={(peer) => void changePeer(peer, "approve")} onDisable={(peer) => void changePeer(peer, "disable")}
        onIssueLease={setDialog} />}
    </PagedList>
  );

  return (
    <section ref={box} data-connections="">
      <div className="mb-3 flex items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <h2 className="text-sm font-semibold text-ink max-sm:hidden">{t("settings-nav.tab_connections")}</h2>
          {(active.length > 0 || waiting.length > 0) && <p data-a2a-summary="" className="text-label text-ink-3">
            {active.length > 0 && <span className="whitespace-nowrap">{t("outbox.a2a_enabled_count", { count: active.length })}</span>}
            {waiting.length > 0 && <>{active.length > 0 && " · "}<span className="whitespace-nowrap text-attention">{t("outbox.a2a_review_count", { count: waiting.length })}</span></>}
          </p>}
        </div>
        <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("settings-connections.connect_intent"))}>{t("outbox.a2a_connect_chat")}</Button>
        <IconButton icon="more" label={t("outbox.a2a_more")} onClick={(e) => setMenu(menu ? null : e.currentTarget)} />
        {menu && <Menu anchor={menu} align="right" width={240} onClose={() => setMenu(null)} items={[
          { key: "manual", label: t("outbox.a2a_manual"), heading: true, onSelect: () => {} },
          { key: "standard", label: t("outbox.a2a_add_standard"), icon: "link", onSelect: () => setDialog("standard") },
          { key: "lease", label: t("outbox.a2a_add_lease"), icon: "download", onSelect: () => setDialog("lease") },
          { key: "refresh", label: t("outbox.refresh"), icon: "retry", divider: true, disabled: !!busy, onSelect: () => void load() },
          { key: "delegations", label: t("todos.delegations"), icon: "send", onSelect: () => navigate({ name: "todos", view: "external" }) },
        ]} />}
      </div>
      <A2APairingRequests onAdded={() => void load()} />
      {error && <div className="mb-3"><ErrorNotice message={t("outbox.a2a_load_failed")} details={error} /></div>}
      {!error && !peers && <Loading />}
      {focus && peers && !selected && <p role="status" className="mb-3 text-label text-ink-2">{t("outbox.a2a_err_peer_unknown")}</p>}
      {searchable && <SearchField value={query} onChange={setQuery} placeholder={t("outbox.a2a_search")} className="mb-3 pointer-coarse:h-11" />}
      {peers && peers.length === 0 && <Group anchor="connections-empty"><SettingsHint>{t("outbox.a2a_no_peers")}</SettingsHint></Group>}
      {needle && shownWaiting.length + shownActive.length === 0 && <NoMatch anchor="connections-no-match" text={t("outbox.a2a_no_match")} onClear={() => setQuery("")} />}
      {shownWaiting.length > 0 && <Group anchor="connections-review" title={<span className="text-attention">{t("outbox.a2a_review_group", { count: shownWaiting.length })}</span>}
        footer={t("outbox.a2a_review_group_note")}>
        {list(shownWaiting)}
      </Group>}
      {shownActive.length > 0 && <Group anchor="connections" title={shownWaiting.length > 0 ? t("outbox.a2a_others") : undefined}>
        {list(shownActive)}
      </Group>}
      {off.length > 0 && <FoldGroup anchor="connections-off" label={t("outbox.a2a_off", { count: off.length })} open={showOff} onToggle={() => setShowOff((x) => !x)}>
        {list(off)}
      </FoldGroup>}
      {dialog === "standard" && <AddStandardAgent open onClose={closed} onSaved={load} />}
      {dialog && dialog !== "standard" && <AddLeaseAgent open peer={dialog === "lease" ? undefined : dialog} onClose={closed} onSaved={load} />}
    </section>
  );
}
