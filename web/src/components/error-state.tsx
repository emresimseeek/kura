import { CircleAlert } from "lucide-react";
import { useEffect } from "react";
import { isApiError } from "@/api/client";
import { NewVersion } from "@/components/new-version";
import { NotFound } from "@/components/not-found";
import { Button } from "@/components/ui/button";
import { SpinnerIcon } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { type ErrorMessages, errorMessage, markErrorShown } from "@/lib/errors";
import { MissingPart } from "@/lib/lazy-part";
import { cn } from "@/lib/utils";

interface ErrorStateProps {
  error: unknown;
  /** Not offered where asking again gives the same answer, such as for something that is gone. */
  onRetry?: () => void;
  /** For where this stays while it is asked again. The button keeps the focus then. */
  retrying?: boolean;
  title?: string;
  /** Title when this stands for a whole page and what it shows is not there. */
  missing?: string;
  /** Texts that fit this place better than the general ones, by code. */
  messages?: ErrorMessages;
  className?: string;
}

export function ErrorState({
  error,
  onRetry,
  retrying = false,
  title,
  missing,
  messages,
  className,
}: ErrorStateProps) {
  if (error instanceof MissingPart) return <NewVersion className={className} />;
  if (missing && isApiError(error, "not_found")) {
    return (
      <div role="alert" className="flex grow flex-col">
        <NotFound title={missing} description={messages?.not_found} />
      </div>
    );
  }
  return (
    <div
      role="alert"
      className={cn(
        "flex grow flex-col items-center justify-center gap-1 px-(--gutter) py-12 text-center",
        className,
      )}
    >
      <CircleAlert aria-hidden="true" className="mb-2 size-6 text-destructive" strokeWidth={1.5} />
      <p className="font-medium">{title ?? t("common.error.title")}</p>
      <p className="max-w-sm text-balance text-muted-foreground">{errorMessage(error, messages)}</p>
      {onRetry && !isApiError(error, "not_found") && !isApiError(error, "forbidden") && (
        <Button
          variant="outline"
          size="sm"
          className="mt-3 aria-disabled:opacity-50"
          aria-disabled={retrying || undefined}
          aria-busy={retrying || undefined}
          onClick={retrying ? undefined : onRetry}
        >
          {retrying && <SpinnerIcon />}
          {t("common.retry")}
        </Button>
      )}
    </div>
  );
}

/** A server error above or below the fields of a form. Renders nothing without one. */
export function FormError({ error, messages }: { error: unknown; messages?: ErrorMessages }) {
  useEffect(() => markErrorShown(error), [error]);
  if (!error) return null;
  return (
    <p role="alert" className="flex items-start gap-1.5 text-destructive text-sm">
      <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      {errorMessage(error, messages)}
    </p>
  );
}
