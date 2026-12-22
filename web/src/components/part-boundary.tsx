import { Component, type ReactNode, Suspense } from "react";
import { ApiError } from "@/api/client";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogTitle,
} from "@/components/ui/dialog";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { MissingPart, retryParts } from "@/lib/lazy-part";

interface PartBoundaryProps {
  /** What stands in place of the part. */
  failed: (error: unknown, retry: () => void) => ReactNode;
  children: ReactNode;
}

/** Around a part that is loaded later, so that its failure does not take the whole screen away. */
export class PartBoundary extends Component<
  PartBoundaryProps,
  { failure: { error: unknown } | null }
> {
  override state: { failure: { error: unknown } | null } = { failure: null };

  static getDerivedStateFromError(error: unknown) {
    return { failure: { error } };
  }

  override render() {
    const { failure } = this.state;
    if (!failure) return this.props.children;
    const retry = () => {
      void retryFailed(failure.error).then(() => this.setState({ failure: null }));
    };
    return this.props.failed(failure.error, retry);
  }
}

/** Gets ready for another try. Only a file that was not reached can be had without a new page. */
export async function retryFailed(error: unknown) {
  if (error instanceof ApiError) await retryParts();
  else window.location.reload();
}

/** Around a dialog that is loaded when it opens. A small one says so when it cannot be had. */
export function DialogPart({ onClose, children }: { onClose: () => void; children: ReactNode }) {
  return (
    <PartBoundary
      failed={(error, retry) => <FailedDialog error={error} onRetry={retry} onClose={onClose} />}
    >
      <Suspense>{children}</Suspense>
    </PartBoundary>
  );
}

function FailedDialog({
  error,
  onRetry,
  onClose,
}: {
  error: unknown;
  onRetry: () => void;
  onClose: () => void;
}) {
  const missing = error instanceof MissingPart;
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent {...(missing && { "aria-describedby": undefined })}>
        <DialogTitle className="pr-8">
          {t(missing ? "common.update.ready" : "common.error.title")}
        </DialogTitle>
        {!missing && <DialogDescription>{errorMessage(error)}</DialogDescription>}
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("common.close")}
          </Button>
          <Button onClick={onRetry}>{t(missing ? "common.update.reload" : "common.retry")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
