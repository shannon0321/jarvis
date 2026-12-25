import { lazy, Suspense } from "react";
import type { Session } from "../../lib/types";
import { ArchivedNotice, SessionDetailNotice } from "../../ui/SessionDetailNotice";

const LazyNotFoundNotice = lazy(() => import("./NotFoundNotice").then((m) => ({ default: m.NotFoundNotice })));
export function ChatSessionNotices({ archivedHere, notFound, noDetails, error, retry }: {
  archivedHere?: Session | null;
  notFound: boolean;
  noDetails: boolean;
  error: string;
  retry: () => void;
}) {
  return <>
    {archivedHere ? <ArchivedNotice session={archivedHere} /> : notFound
      ? <Suspense fallback={null}><LazyNotFoundNotice retry={retry} /></Suspense>
      : noDetails && <SessionDetailNotice error={error} retry={retry} />}
  </>;
}
