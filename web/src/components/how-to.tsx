import { useLocation } from "@tanstack/react-router";
import { CircleHelp, X } from "lucide-react";
import {
  type RefObject,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from "@/components/ui/sheet";
import { t } from "@/i18n";

export const howToTopics = [
  "runners",
  "team",
  "docsServers",
  "apiKeys",
  "members",
  "workspaceStandards",
  "projectStandards",
  "github",
  "code",
  "errorSources",
  "forAgents",
  "transitions",
  "releasesSettings",
  "releases",
  "webhooks",
  "automations",
] as const;

export type HowToTopic = (typeof howToTopics)[number];

const wideQuery = "(min-width: 1024px)";

function subscribeWide(callback: () => void) {
  const media = window.matchMedia(wideQuery);
  media.addEventListener("change", callback);
  return () => media.removeEventListener("change", callback);
}

function getWideSnapshot() {
  return window.matchMedia(wideQuery).matches;
}

export interface HowToController {
  topic: HowToTopic;
  open: boolean;
  panelId: string;
  triggerRef: RefObject<HTMLButtonElement | null>;
  toggle: () => void;
  close: () => void;
}

/** Manages open state per screen so every screen starts closed by default. */
export function useHowTo(topic: HowToTopic | undefined): HowToController | null {
  const { pathname } = useLocation();
  const key = topic ? `${pathname}:${topic}` : "";
  const [openKey, setOpenKey] = useState<string | null>(null);
  const panelId = useId();
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const open = Boolean(topic) && openKey === key;

  const toggle = useCallback(() => {
    if (!topic) return;
    setOpenKey((current) => (current === key ? null : key));
  }, [topic, key]);

  const close = useCallback(() => {
    setOpenKey(null);
  }, []);

  if (!topic) return null;
  return { topic, open, panelId, triggerRef, toggle, close };
}

/** Quiet trigger placed in the same top-bar spot across every screen that offers a guide. */
export function HowToButton({ controller }: { controller: HowToController }) {
  return (
    <Button
      ref={controller.triggerRef}
      variant="ghost"
      className="bar-extra text-muted-foreground hover:text-foreground aria-expanded:bg-muted aria-expanded:text-foreground"
      aria-expanded={controller.open}
      aria-controls={controller.open ? controller.panelId : undefined}
      onClick={controller.toggle}
    >
      <CircleHelp aria-hidden="true" />
      <span className="@max-xl:sr-only">{t("howTo.button")}</span>
    </Button>
  );
}

/** What stands between backticks is a command. */
function Text({ children }: { children: string }) {
  return children.split("`").map((part, index) =>
    index % 2 === 0 ? (
      part
    ) : (
      <code key={part} className="rounded bg-muted px-1 py-0.5 font-mono text-foreground text-xs">
        {part}
      </code>
    ),
  );
}

function HowToBody({ topic }: { topic: HowToTopic }) {
  const steps = [t(`howTo.${topic}.step1`), t(`howTo.${topic}.step2`), t(`howTo.${topic}.step3`)];
  const example = t(`howTo.${topic}.example`);
  const exampleNote = t(`howTo.${topic}.exampleNote`);

  return (
    <div className="grid gap-4 text-sm leading-5">
      <p className="text-muted-foreground">
        <Text>{t(`howTo.${topic}.summary`)}</Text>
      </p>
      <section className="grid gap-1.5">
        <h3 className="font-medium text-foreground">{t("howTo.steps")}</h3>
        <ol className="grid list-decimal gap-1.5 pl-5 text-muted-foreground">
          {steps.map((step) => (
            <li key={step}>
              <Text>{step}</Text>
            </li>
          ))}
        </ol>
      </section>
      <section className="grid min-w-0 gap-1.5">
        <h3 className="font-medium text-foreground">{t("howTo.example")}</h3>
        <pre
          // biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard users can scroll sideways when a command is wider than the panel
          tabIndex={0}
          className="overflow-x-auto overscroll-x-contain whitespace-pre rounded-lg border bg-muted/50 px-3 py-2 font-mono text-foreground text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {example}
        </pre>
        {exampleNote && (
          <p className="text-muted-foreground text-xs">
            <Text>{exampleNote}</Text>
          </p>
        )}
      </section>
      <section className="grid gap-1">
        <h3 className="font-medium text-foreground">{t("howTo.next")}</h3>
        <p className="text-muted-foreground">
          <Text>{t(`howTo.${topic}.next`)}</Text>
        </p>
      </section>
    </div>
  );
}

/** Side panel beside the page on wide screens (`aside`), or a full-width sheet on phones. */
export function HowToPanel({ controller }: { controller: HowToController }) {
  const isWide = useSyncExternalStore(subscribeWide, getWideSnapshot, () => true);
  if (isWide) return <HowToAside controller={controller} />;
  return <HowToSheet controller={controller} />;
}

function HowToAside({ controller }: { controller: HowToController }) {
  const { topic, open, panelId, triggerRef, close } = controller;
  const titleId = useId();
  const asideRef = useRef<HTMLElement>(null);

  const closeAndReturnFocus = useCallback(() => {
    close();
    triggerRef.current?.focus({ preventScroll: true });
  }, [close, triggerRef]);

  useEffect(() => {
    if (!open) return;
    asideRef.current?.focus({ preventScroll: true });
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      if (
        event.target instanceof Element &&
        event.target.closest("[role=dialog],[role=menu],[role=listbox],[role=combobox]")
      ) {
        return;
      }
      event.preventDefault();
      closeAndReturnFocus();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, closeAndReturnFocus]);

  if (!open) return null;

  return (
    <aside
      ref={asideRef}
      id={panelId}
      tabIndex={-1}
      aria-labelledby={titleId}
      className="panel content-area flex w-[clamp(20rem,25vw,25rem)] shrink-0 flex-col outline-none focus-visible:ring-0"
    >
      <div
        data-edges=""
        className="flex h-11 shrink-0 items-center justify-between gap-2 border-b px-(--gutter)"
      >
        <h2 id={titleId} className="min-w-0 truncate font-medium text-foreground">
          {t(`howTo.${topic}.title`)}
        </h2>
        <Button
          variant="ghost"
          size="icon-sm"
          edge="end"
          aria-label={t("common.close")}
          onClick={closeAndReturnFocus}
        >
          <X aria-hidden="true" />
        </Button>
      </div>
      <ScrollArea tabIndex={-1} className="p-(--gutter)">
        <HowToBody topic={topic} />
      </ScrollArea>
    </aside>
  );
}

function HowToSheet({ controller }: { controller: HowToController }) {
  const { topic, open, panelId, close } = controller;

  return (
    <Sheet open={open} onOpenChange={(next) => !next && close()}>
      <SheetContent
        id={panelId}
        side="right"
        showCloseButton={false}
        className="content-area gap-0 p-0 max-md:border-l-0 data-[side=right]:w-full data-[side=right]:max-w-full data-[side=right]:sm:max-w-md"
      >
        <div
          data-edges=""
          className="flex h-11 shrink-0 items-center justify-between gap-2 border-b px-(--gutter)"
        >
          <SheetTitle className="min-w-0 truncate font-medium text-foreground">
            {t(`howTo.${topic}.title`)}
          </SheetTitle>
          <SheetClose asChild>
            <Button variant="ghost" size="icon-sm" edge="end" aria-label={t("common.close")}>
              <X aria-hidden="true" />
            </Button>
          </SheetClose>
        </div>
        <SheetDescription className="sr-only">{t(`howTo.${topic}.summary`)}</SheetDescription>
        <ScrollArea tabIndex={-1} className="p-(--gutter)">
          <HowToBody topic={topic} />
        </ScrollArea>
      </SheetContent>
    </Sheet>
  );
}
