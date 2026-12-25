import { useNavigate, useSearch } from "@tanstack/react-router";
import { X } from "lucide-react";
import { Suspense, useEffect, useEffectEvent, useRef, useState } from "react";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { DialogPart, PartBoundary } from "@/components/part-boundary";
import { useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { IssueActionHost } from "./actions/host";
import { IssuePanel, NewIssueDialog } from "./lazy";
import { issuePanelClass, issuePanelHeadClass } from "./measures";
import { type NewIssueRequest, serveNewIssue } from "./new-issue";
import { serveOpenIssue } from "./open-issue";
import { useIssueAhead } from "./panel-ahead";
import { useIssuePanelMotion } from "./panel-motion";
import { IssuePanelSkeleton } from "./skeletons";

/** The side panel, the "new issue" dialog and the actions of issues. The shell renders it once per workspace. */
export function IssuePanelHost() {
  useIssueAhead(useWorkspace().id);
  const { issue } = useSearch({ strict: false });
  const navigate = useNavigate();
  const [request, setRequest] = useState<NewIssueRequest | null>(null);
  const current = useRef<NewIssueRequest | null>(null);

  const show = (ref: string | undefined) => {
    void navigate({ to: ".", search: (previous) => ({ ...previous, issue: ref }) });
  };
  const open = useEffectEvent(show);
  useEffect(() => serveOpenIssue((ref) => open(ref)), []);
  useEffect(
    () =>
      serveNewIssue((next) => {
        // While the dialog is open, it keeps what was typed there.
        if (current.current) {
          next.resolve(null);
          return;
        }
        current.current = next;
        setRequest(next);
      }),
    [],
  );

  const finish: NewIssueRequest["resolve"] = (created) => {
    request?.resolve(created);
    current.current = null;
    setRequest(null);
  };

  return (
    <>
      {issue && (
        <PartBoundary
          failed={(error, retry) => (
            <FailedPanel
              issueRef={issue}
              error={error}
              onRetry={retry}
              onClose={() => show(undefined)}
            />
          )}
        >
          <Suspense fallback={<IssuePanelSkeleton issueRef={issue} />}>
            <IssuePanel issueRef={issue} onClose={() => show(undefined)} />
          </Suspense>
        </PartBoundary>
      )}
      <IssueActionHost />
      {request && (
        <DialogPart onClose={() => finish(null)}>
          <NewIssueDialog options={request.options} onDone={finish} />
        </DialogPart>
      )}
    </>
  );
}

/** The place of the panel when its code could not be loaded. */
function FailedPanel({
  issueRef,
  error,
  onRetry,
  onClose,
}: {
  issueRef: string;
  error: unknown;
  onRetry: () => void;
  onClose: () => void;
}) {
  const panel = useRef<HTMLElement>(null);
  useIssuePanelMotion(panel);
  useShortcut("close", onClose);
  return (
    <aside
      ref={panel}
      aria-label={t("issues.panel.label", { key: issueRef })}
      className={issuePanelClass}
    >
      <div className={issuePanelHeadClass}>
        <Actions>
          <IconButton label={t("common.close")} shortcut="close" onClick={onClose}>
            <X aria-hidden="true" />
          </IconButton>
        </Actions>
      </div>
      <ErrorState error={error} onRetry={onRetry} />
    </aside>
  );
}
