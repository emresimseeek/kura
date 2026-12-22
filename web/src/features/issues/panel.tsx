import { lazyRouteComponent, useNavigate, useSearch } from "@tanstack/react-router";
import { Suspense, useEffect, useEffectEvent, useRef, useState } from "react";
import { IssueActionHost } from "./actions/host";
import { type NewIssueRequest, serveNewIssue } from "./new-issue";
import { serveOpenIssue } from "./open-issue";

// Loaded with the first issue that is opened, not with the shell. The router's way of loading gets
// the page again when an update has taken the file away.
const IssuePanel = lazyRouteComponent(() => import("./detail/issue-panel"));
const NewIssueDialog = lazyRouteComponent(() => import("./new-issue-dialog"));

/** The side panel, the "new issue" dialog and the actions of issues. The shell renders it once per workspace. */
export function IssuePanelHost() {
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
        <Suspense>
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
