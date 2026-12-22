import { Bell, BellOff, Ellipsis, Link2 } from "lucide-react";
import { useWatch } from "@/api/issues";
import type { IssueDetail } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { useCurrentIssue } from "../actions/current";
import { openIssueMenu, placeOf, runIssueAction } from "../actions/request";

/** Watch, copy link and the menu with everything else that can be done with the open issue. */
export function IssueActions({
  issue,
  disabled,
}: {
  issue: IssueDetail;
  /** While only what a list holds is known. */
  disabled: boolean;
}) {
  const watch = useWatch(issue.id);
  useCurrentIssue(issue);

  return (
    <>
      <IconButton
        label={t(issue.watching ? "issues.action.unwatch" : "issues.action.watch")}
        aria-pressed={issue.watching}
        disabled={disabled || watch.isPending}
        // For so short a time it does not turn grey.
        className={disabled ? "disabled:opacity-100" : undefined}
        onClick={() => watch.mutate(!issue.watching)}
      >
        {issue.watching ? <Bell aria-hidden="true" /> : <BellOff aria-hidden="true" />}
      </IconButton>
      <IconButton
        label={t("issues.action.copyLink")}
        onClick={() => runIssueAction({ action: "copyLink", issues: [issue] })}
      >
        <Link2 aria-hidden="true" />
      </IconButton>
      <IconButton
        label={t("common.actions")}
        shortcut="issueMenu"
        aria-haspopup="menu"
        onClick={(event) => {
          // Some browsers do not focus a clicked button, and the menu gives the focus back to it.
          event.currentTarget.focus();
          openIssueMenu({ issues: [issue], at: placeOf(event.currentTarget) });
        }}
      >
        <Ellipsis aria-hidden="true" />
      </IconButton>
    </>
  );
}
