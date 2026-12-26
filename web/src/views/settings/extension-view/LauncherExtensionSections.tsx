import { useEffect, useMemo, useState } from "react";
import { ExtensionOwnerScope } from "../../../lib/extension-owner";
import { uiPlaces, type UIPlace } from "../../../lib/extension-ui";
import { Icon } from "../../../ui/icons";
import { LegacyExtensionUI } from "./LegacyExtensionUI";

/**
 * The extensions' sections on a launcher's page (placement launcher_section): one per extension whose gateway matches. An
 * extension that says this launcher is not its gateway (404 unsupported) leaves no trace; nothing listed, nothing drawn.
 */
export function LauncherExtensionSections({ launcher, machine }: { launcher: string; machine?: string }) {
  const [places, setPlaces] = useState<UIPlace[]>([]);
  useEffect(() => {
    let live = true;
    setPlaces([]);
    uiPlaces("launcher_section", launcher, machine).then(
      (l) => live && setPlaces(l),
      () => {}, // an older hub, or no extensions: no section
    );
    return () => {
      live = false;
    };
  }, [launcher, machine]);
  return (
    <>
      {places.map((u) => (
        <LauncherSection key={`${u.extension}/${u.id}`} place={u} launcher={launcher} machine={machine} />
      ))}
    </>
  );
}

function LauncherSection({ place, launcher, machine }: { place: UIPlace; launcher: string; machine?: string }) {
  const [gone, setGone] = useState(false);
  const context = useMemo(() => ({ launcher, machine }), [launcher, machine]);
  if (gone) return null;
  return (
    <div data-extension-section={`${place.extension}/${place.id}`}>
      <div className="mb-1 flex items-center gap-1.5 text-submeta font-medium text-ink-3">
        <Icon name="extension" size={11} className="shrink-0" />
        {place.title}
      </div>
      {/* the extension's own id scopes what a graph's `key` keeps (lib/extension-owner.tsx) */}
      <ExtensionOwnerScope owner={place.extension}>
        {/* System/embedded slots always draw as HTTP snapshots; call LegacyExtensionUI directly to avoid a cycle. */}
        <LegacyExtensionUI extension={place.extension} ui={place.id} context={context} embedded onUnsupported={() => setGone(true)} />
      </ExtensionOwnerScope>
    </div>
  );
}
