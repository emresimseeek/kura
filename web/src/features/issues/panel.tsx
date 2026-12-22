import { useNavigate, useSearch } from "@tanstack/react-router";
import { Suspense, useEffect, useEffectEvent, useRef, useState } from "react";
import { useWorkspace } from "@/features/shell";
import { IssueActionHost } from "./actions/host";
import { IssuePanel, NewIssueDialog } from "./lazy";
import { type NewIssueRequest, serveNewIssue } from "./new-issue";
import { serveOpenIssue } from "./open-issue";
import { useIssueAhead } from "./panel-ahead";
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

  return (
    <>
      {issue && (
        <Suspense fallback={<IssuePanelSkeleton issueRef={issue} />}>
          <IssuePanel issueRef={issue} onClose={() => show(undefined)} />
        </Suspense>
      )}
      <IssueActionHost />
      {request && (
        <Suspense>
          <NewIssueDialog
            options={request.options}
            onDone={(created) => {
              request.resolve(created);
              current.current = null;
              setRequest(null);
            }}
          />
        </Suspense>
      )}
    </>
  );
}
