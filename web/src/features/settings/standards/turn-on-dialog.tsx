import type { UseQueryResult } from "@tanstack/react-query";
import type { IncompleteCount } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ErrorState } from "@/components/error-state";
import { t } from "@/i18n";

/** Says how much is incomplete before standards are turned on. */
export function TurnOnDialog({
  open,
  onClose,
  incomplete,
  onConfirm,
}: {
  open: boolean;
  onClose: () => void;
  /** Loads while the dialog is open. */
  incomplete: UseQueryResult<IncompleteCount>;
  onConfirm: () => Promise<unknown>;
}) {
  // An older count can be wrong by now.
  const count = incomplete.isFetching ? undefined : incomplete.data;
  const failed = incomplete.isError && !incomplete.isFetching;
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={(next) => !next && onClose()}
      title={t("standards.switch.confirmTitle")}
      description={
        <div aria-live="polite" className="grid gap-2">
          {count && <Counted {...count} />}
          {!count && !failed && <p>{t("standards.switch.counting")}</p>}
        </div>
      }
      confirmLabel={t("standards.switch.confirm")}
      destructive={false}
      disabled={!count}
      onConfirm={onConfirm}
    >
      {failed && <ErrorState error={incomplete.error} onRetry={() => void incomplete.refetch()} />}
    </ConfirmDialog>
  );
}

function Counted({ issues, pages }: IncompleteCount) {
  if (issues + pages === 0) return <p>{t("standards.switch.none")}</p>;
  return (
    <>
      <ul className="text-foreground tabular-nums">
        {issues > 0 && <li>{t("standards.switch.issues", { count: issues })}</li>}
        {pages > 0 && <li>{t("standards.switch.pages", { count: pages })}</li>}
      </ul>
      <p>{t("standards.switch.keeps")}</p>
    </>
  );
}
