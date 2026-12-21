import { Copy } from "lucide-react";
import { toast } from "sonner";
import { useDuplicateIssue } from "@/api/issue-extras";
import type { IssueDetail } from "@/api/types";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";

/** For a DropdownMenu. Without onDuplicated the copy opens in the side panel. */
export function DuplicateIssueItem({
  issueId,
  onDuplicated = (copy) => openIssue(copy.key),
}: {
  issueId: string;
  onDuplicated?: (copy: IssueDetail) => void;
}) {
  const duplicate = useDuplicateIssue();

  const run = () => {
    // The promise still settles after the menu has closed and unmounted this item.
    duplicate.mutateAsync({ id: issueId }).then(
      (copy) => {
        toast(t("extras.duplicate.done", { key: copy.key }));
        onDuplicated(copy);
      },
      // The query client shows the reason.
      () => {},
    );
  };

  return (
    <DropdownMenuItem onSelect={run}>
      <Copy aria-hidden="true" />
      {t("extras.duplicate.action")}
    </DropdownMenuItem>
  );
}
