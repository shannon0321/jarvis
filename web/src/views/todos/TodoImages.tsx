import { Suspense, useState } from "react";
import { t } from "../../i18n";
import { lazyPage } from "../../lib/lazy-page";
import type { Todo } from "../../lib/todos";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { Button } from "../../ui/atoms";
import { useStoredTodoImages } from "./use-stored-todo-images";

const TodoImageViewer = lazyPage(() => import("../../ui/ImageViewer").then((m) => m.ImageViewer));

export function TodoImages({ todo, owner }: { todo: Todo; owner: string }) {
  const { images, entries, retry } = useStoredTodoImages(todo, owner);
  const [open, setOpen] = useState<string>();
  const shown = images.map((image, index) => {
    const entry = entries?.get(image.id);
    return { image, entry, name: image.name?.trim() || t("todos.image_label", { n: index + 1 }) };
  });
  const ready = shown.flatMap(({ image, entry, name }) => entry?.url ? [{ id: image.id, name, url: entry.url, mime: image.mime }] : []);
  const failed = shown.filter(({ entry }) => entry?.state === "failed");
  const openAt = ready.findIndex((image) => image.id === open);
  if (!images.length) return null;
  return (
    <section className="mt-4" aria-label={t("todos.images_section", { count: images.length })}>
      <div className="mb-2 text-submeta font-medium text-ink-3">{t("todos.images_section", { count: images.length })}</div>
      <AttachmentTray attachments={ready} onOpen={setOpen} openLabel={(name) => t("todos.image_open", { name })} />
      {ready.length === 0 && failed.length === 0 && <p className="text-submeta text-ink-3">{t("todos.images_loading")}</p>}
      {failed.length > 0 && (
        <div className="mt-2 flex flex-wrap gap-2">
          {failed.map(({ image, name }) => (
            <Button key={image.id} tone="quiet" icon="retry" className="touch-hit whitespace-nowrap" onClick={() => retry(image.id)}>
              {t("todos.image_retry", { name })}
            </Button>
          ))}
        </div>
      )}
      {openAt >= 0 && (
        <Suspense fallback={null}>
          <TodoImageViewer
            images={ready.map((image) => ({ id: image.id, src: image.url, mime: image.mime, label: image.name, name: image.name }))}
            start={openAt}
            onClose={() => setOpen(undefined)}
          />
        </Suspense>
      )}
    </section>
  );
}
