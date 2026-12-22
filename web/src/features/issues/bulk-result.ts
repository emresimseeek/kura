import { toast } from "sonner";
import { useBulkIssues } from "@/api/issues";
import type { BulkResult } from "@/api/types";
import { t } from "@/i18n";
import { codeMessage } from "@/lib/errors";

/** Says how many issues a change left out, and why the first of them. */
export function reportFailed({ failed }: BulkResult) {
  const [example] = failed;
  if (!example) return;
  const detail = codeMessage(example.code, example.detail);
  toast.error(t("issues.bulk.failed", { count: failed.length, detail }));
}

/** So that the message goes away when the key brings the issues back. */
export const trashToast = (ids: string[]) => `trash-${ids[0]}`;

/** Moves several issues to the trash, says so and offers to bring them back. */
export function useTrashIssues(): (ids: string[]) => Promise<void> {
  const bulk = useBulkIssues();
  return async (all) => {
    const result = await bulk.mutateAsync({ ids: all, action: "delete" });
    reportFailed(result);
    const failed = new Set(result.failed.map(({ id }) => id));
    const ids = all.filter((id) => !failed.has(id));
    if (ids.length === 0) return;
    // A failure is shown as a toast by the query client.
    const undo = () =>
      void bulk.mutateAsync({ ids, action: "restore" }).then(reportFailed, () => {});
    toast.success(t("issues.bulk.trashed", { count: ids.length }), {
      id: trashToast(ids),
      action: { label: t("issues.action.undo"), onClick: undo },
    });
  };
}
