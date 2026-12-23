import { Link } from "@tanstack/react-router";
import { Replace } from "lucide-react";
import { useState } from "react";
import { useFindUser } from "@/api/members";
import type { Page } from "@/api/types";
import { useMinute } from "@/components/relative-time";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatDateTime, formatRelative } from "@/lib/format";
import { HistoryDialog } from "./history-dialog";
import { Notice } from "./notice";
import { useWiki } from "./space";

/** Whether somebody confirmed the page and whether it changed since. Nothing while nobody has. */
export function PageState({ page }: { page: Page }) {
  const findUser = useFindUser(useWiki().workspaceId);
  const [comparing, setComparing] = useState(false);
  useMinute();
  const { confirmed } = page;
  if (!confirmed) return null;

  const name = creditName(findUser(confirmed.by), null);
  const exact = formatDateTime(confirmed.at);
  if (!confirmed.changed) {
    return (
      <span title={exact} className="min-w-0 truncate @xl:ml-2">
        {t("wiki.state.confirmed", { name, when: formatRelative(confirmed.at) })}
      </span>
    );
  }
  return (
    <>
      <button
        type="button"
        title={exact}
        onClick={() => setComparing(true)}
        // The room to press is larger than the line of text.
        className="relative flex min-w-0 rounded-sm outline-none after:absolute after:-inset-2 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring @xl:ml-2"
      >
        <span className="truncate underline underline-offset-2">
          {t("wiki.state.changed", { name })}
        </span>
      </button>
      <HistoryDialog
        page={page}
        since={confirmed.revision}
        open={comparing}
        onOpenChange={setComparing}
      />
    </>
  );
}

/** Leads to the page that took the place of this one. */
export function ReplacedNotice({ page: { replaced_by: next } }: { page: Page }) {
  if (!next) return null;
  return (
    <Notice
      icon={<Replace aria-hidden="true" />}
      text={
        next.id === null ? (
          t("wiki.state.replacedHidden")
        ) : (
          <>
            {t("wiki.state.replacedNotice")}{" "}
            <Link
              to="/p/$id"
              params={{ id: next.id }}
              className="break-words rounded-sm font-medium underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {next.title}
            </Link>
          </>
        )
      }
    />
  );
}
