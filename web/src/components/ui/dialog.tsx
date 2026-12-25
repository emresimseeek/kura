"use client";

import { cn } from "cn";
import { XIcon } from "lucide-react";
import { Dialog as DialogPrimitive } from "radix-ui";
import type * as React from "react";
import { Button } from "@/components/ui/button";
import { useReturnFocus } from "@/components/ui/return-focus";
import { t } from "@/i18n";

function Dialog({ ...props }: React.ComponentProps<typeof DialogPrimitive.Root>) {
  return <DialogPrimitive.Root data-slot="dialog" {...props} />;
}

function DialogTrigger({ ...props }: React.ComponentProps<typeof DialogPrimitive.Trigger>) {
  return <DialogPrimitive.Trigger data-slot="dialog-trigger" {...props} />;
}

function DialogPortal({ ...props }: React.ComponentProps<typeof DialogPrimitive.Portal>) {
  return <DialogPrimitive.Portal data-slot="dialog-portal" {...props} />;
}

function DialogClose({ ...props }: React.ComponentProps<typeof DialogPrimitive.Close>) {
  return <DialogPrimitive.Close data-slot="dialog-close" {...props} />;
}

function DialogOverlay({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Overlay>) {
  return (
    <DialogPrimitive.Overlay
      data-slot="dialog-overlay"
      className={cn(
        "fixed inset-0 isolate z-50 bg-black/40 ease-(--motion-ease) data-open:duration-(--motion-dialog) data-closed:duration-(--motion-menu) data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0 data-closed:fill-mode-forwards",
        className,
      )}
      {...props}
    />
  );
}

/**
 * A column of DialogHeader, DialogBody and DialogFooter. A form around some of them is `contents`, so
 * that they stay parts of the column. Inside, 100cqw is the width of the content.
 */
function DialogContent({
  className,
  children,
  showCloseButton = true,
  instant = false,
  onCloseAutoFocus,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Content> & {
  showCloseButton?: boolean;
  /** Opens and closes without motion, for dialogs that a key press opens. */
  instant?: boolean;
}) {
  const focus = useReturnFocus(onCloseAutoFocus);
  return (
    <DialogPortal>
      <DialogOverlay
        className={cn(
          instant &&
            "duration-0 data-open:duration-0 data-closed:duration-0 data-open:animate-none data-closed:animate-none",
        )}
      />
      <DialogPrimitive.Content
        data-slot="dialog-content"
        className={cn(
          "@container fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] flex-col overflow-y-auto -translate-x-1/2 -translate-y-1/2 gap-4 rounded-xl bg-popover p-(--gutter) text-sm text-popover-foreground ring-1 ring-foreground/10 ease-(--motion-ease) data-open:duration-(--motion-dialog) data-closed:duration-(--motion-menu) data-closed:fill-mode-forwards outline-none [--gutter:1rem] sm:max-w-md sm:[--gutter:1.5rem] data-open:animate-in data-open:fade-in-0 data-open:zoom-in-95 data-closed:animate-out data-closed:fade-out-0 data-closed:zoom-out-95",
          instant &&
            "duration-0 data-open:duration-0 data-closed:duration-0 data-open:animate-none data-closed:animate-none",
          className,
        )}
        {...props}
        {...focus}
      >
        {children}
        {showCloseButton && (
          <DialogPrimitive.Close data-slot="dialog-close" asChild>
            <Button
              variant="ghost"
              className="absolute top-[calc(var(--gutter)-0.25rem)] right-[calc(var(--gutter)-0.375rem)]"
              size="icon-sm"
            >
              <XIcon />
              <span className="sr-only">{t("common.close")}</span>
            </Button>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Content>
    </DialogPortal>
  );
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex shrink-0 flex-col gap-2", className)}
      {...props}
    />
  );
}

/**
 * What lies between the head and the foot. It scrolls when it does not fit, while they stay. In a
 * very low window the whole dialog scrolls instead.
 */
function DialogBody({ className, children, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-body"
      // Over the free room at the sides, and 4 px of it above and below, for the rings of the fields.
      // Relative, so that hidden fields scroll along.
      className="relative -mx-(--gutter) -my-1 flex min-h-0 flex-col overflow-x-hidden overflow-y-auto overscroll-contain px-(--gutter) py-1 [@media(max-height:22rem)]:shrink-0"
      {...props}
    >
      <div
        className={cn("beside-scrollbar grid shrink-0 grid-cols-1 content-start gap-4", className)}
      >
        {children}
      </div>
    </div>
  );
}

function DialogFooter({
  className,
  showCloseButton = false,
  children,
  ...props
}: React.ComponentProps<"div"> & {
  showCloseButton?: boolean;
}) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        "-mx-(--gutter) -mb-(--gutter) flex shrink-0 flex-col-reverse gap-2 rounded-b-xl border-t bg-muted/50 px-(--gutter) py-4 sm:flex-row sm:justify-end",
        className,
      )}
      {...props}
    >
      {children}
      {showCloseButton && (
        <DialogPrimitive.Close asChild>
          <Button variant="outline">{t("common.close")}</Button>
        </DialogPrimitive.Close>
      )}
    </div>
  );
}

/** Its first line leaves room for the button that closes the dialog. */
function DialogTitle({ className, ...props }: React.ComponentProps<typeof DialogPrimitive.Title>) {
  return (
    <DialogPrimitive.Title
      data-slot="dialog-title"
      className={cn("pr-8 text-sm font-semibold", className)}
      {...props}
    />
  );
}

function DialogDescription({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn(
        "text-sm text-muted-foreground *:[a]:underline *:[a]:underline-offset-3 *:[a]:hover:text-foreground",
        className,
      )}
      {...props}
    />
  );
}

export {
  Dialog,
  DialogBody,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogOverlay,
  DialogPortal,
  DialogTitle,
  DialogTrigger,
};
