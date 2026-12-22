import { type FormEvent, type ReactNode, useId, useState } from "react";
import { FormError } from "@/components/error-state";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { DialogBody } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import type { ErrorMessages } from "@/lib/errors";

interface ConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  /** The dialog stays open while this runs, closes when it succeeds and shows the error when not. */
  onConfirm: () => unknown;
  /** Off for harmless questions. */
  destructive?: boolean;
  /** While there is nothing to confirm yet, for example before a count is known. */
  disabled?: boolean;
  /** The person must type this first, for example the name of a project. */
  confirmText?: string;
  /** Texts for errors that fit this question better than the general ones. */
  messages?: ErrorMessages;
  /** Extra fields, for example where to move the issues of a deleted status. */
  children?: ReactNode;
}

export function ConfirmDialog({ open, onOpenChange, ...content }: ConfirmDialogProps) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <ConfirmContent {...content} onDone={() => onOpenChange(false)} />
      </AlertDialogContent>
    </AlertDialog>
  );
}

function ConfirmContent({
  title,
  description,
  confirmLabel,
  onConfirm,
  destructive = true,
  disabled = false,
  confirmText,
  messages,
  children,
  onDone,
}: Omit<ConfirmDialogProps, "open" | "onOpenChange"> & { onDone: () => void }) {
  const [typed, setTyped] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const inputId = useId();

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setPending(true);
    setError(null);
    try {
      await onConfirm();
      onDone();
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  };

  return (
    <form onSubmit={submit} className="contents">
      <AlertDialogHeader>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription asChild>
          <div>{description}</div>
        </AlertDialogDescription>
      </AlertDialogHeader>
      {(children || confirmText !== undefined) && (
        <DialogBody>
          {children}
          {confirmText !== undefined && (
            <div className="grid gap-2">
              <Label htmlFor={inputId}>{t("common.confirm.type", { text: confirmText })}</Label>
              <Input
                id={inputId}
                value={typed}
                autoComplete="off"
                onChange={(event) => setTyped(event.target.value)}
              />
            </div>
          )}
        </DialogBody>
      )}
      <FormError error={error} messages={messages} />
      <AlertDialogFooter>
        <AlertDialogCancel type="button" disabled={pending}>
          {t("common.cancel")}
        </AlertDialogCancel>
        <Button
          type="submit"
          variant={destructive ? "destructive" : "default"}
          pending={pending}
          disabled={disabled || (confirmText !== undefined && typed.trim() !== confirmText)}
        >
          {confirmLabel}
        </Button>
      </AlertDialogFooter>
    </form>
  );
}
