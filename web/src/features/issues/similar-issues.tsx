import { ChevronDown, X } from "lucide-react";
import { type ReactNode, type RefObject, useEffect, useEffectEvent, useId, useState } from "react";
import { useSimilarIssues } from "@/api/issues";
import type { ProjectDetail } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Actions } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { useWorkspace } from "@/features/shell";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** Closes the list when it is open, and says whether it was. */
export type CloseSimilar = RefObject<(() => boolean) | null>;

interface SimilarIssuesProps {
  project: ProjectDetail;
  /** What is typed so far. */
  title: string;
  /** An issue that is no news, such as the one above the new one. */
  except: string | undefined;
  /** For Esc, which the dialog around this hears first. */
  closer: CloseSimilar;
  /** The title field. The class name leaves room at its end. */
  children: (className: string) => ReactNode;
}

/**
 * Open issues that may say the same as the one whose title is being typed. They lie over what comes
 * below the title, so nothing moves, and open by themselves once. Leaving the title folds them into
 * a count at its end, and closing them ends it.
 */
export function SimilarIssues({ project, title, except, closer, children }: SimilarIssuesProps) {
  const workspace = useWorkspace();
  const listId = useId();
  const [state, setState] = useState<"new" | "open" | "folded" | "closed">("new");
  const [focused, setFocused] = useState(false);
  const typed = title.trim();
  const settled = useDebounced(typed, 400);
  const wanted = state !== "closed" && typed !== "";
  const similar = useSimilarIssues(project.id, wanted ? settled : "", except);
  const found = (wanted && similar.data) || [];
  const some = found.length > 0;
  const open = some && (state === "open" || (state === "new" && focused));

  const close = useEffectEvent(() => {
    if (open) setState("closed");
    return open;
  });
  useEffect(() => {
    closer.current = () => close();
    return () => {
      closer.current = null;
    };
  }, [closer]);

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: it only notices where the focus is
    <div
      className="relative"
      onFocus={() => setFocused(true)}
      onBlur={(event) => {
        // Another window has the focus. This one gets it back at the same place.
        if (document.activeElement === event.target) return;
        if (event.currentTarget.contains(event.relatedTarget)) return;
        setFocused(false);
        if (open) setState("folded");
      }}
    >
      {children(some ? "pr-26" : "")}
      <p role="status" className="sr-only">
        {some && `${t("issues.similar.title")}: ${found.map((issue) => issue.key).join(", ")}`}
      </p>
      {some && (
        <Button
          type="button"
          variant="ghost"
          size="xs"
          aria-expanded={open}
          aria-controls={open ? listId : undefined}
          className="absolute top-1 right-1 text-muted-foreground"
          onClick={() => setState(open ? "folded" : "open")}
        >
          {t("issues.similar.count", { count: found.length })}
          <ChevronDown
            aria-hidden="true"
            className={cn(
              "transition-transform duration-(--motion-menu) ease-(--motion-ease)",
              open && "rotate-180",
            )}
          />
        </Button>
      )}
      {open && (
        <section
          id={listId}
          aria-label={t("issues.similar.title")}
          // Takes the focus of a click beside the links, which would fold it otherwise.
          tabIndex={-1}
          className="absolute inset-x-0 top-full z-20 mt-1 rounded-lg bg-popover p-1 shadow-md outline-none ring-1 ring-foreground/10"
        >
          <div className="flex h-7 items-center gap-2 px-2 text-muted-foreground text-xs">
            <span className="min-w-0 flex-1 truncate font-medium">{t("issues.similar.title")}</span>
            <Actions>
              <IconButton
                size="icon-xs"
                label={t("common.close")}
                onClick={(event) => {
                  event.currentTarget
                    .closest("form")
                    ?.querySelector<HTMLInputElement>("[data-title]")
                    ?.focus();
                  setState("closed");
                }}
              >
                <X aria-hidden="true" />
              </IconButton>
            </Actions>
          </div>
          <ul>
            {found.map((issue) => {
              const status = project.statuses.find((item) => item.id === issue.status_id);
              return (
                <li key={issue.id}>
                  {/* In a tab of its own, so that what is typed here stays. */}
                  <a
                    href={`/w/${workspace.slug}/issue/${issue.key}`}
                    target="_blank"
                    rel="noreferrer"
                    aria-describedby={`${listId}-tab`}
                    className="flex min-h-8 items-center gap-2 rounded-md px-2 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset pointer-coarse:min-h-11"
                  >
                    {status && <StatusIcon status={status} />}
                    <span className="shrink-0 text-muted-foreground text-xs tabular-nums @md:min-w-16">
                      {issue.key}
                    </span>
                    <span className="line-clamp-2 min-w-0 @md:line-clamp-1">{issue.title}</span>
                  </a>
                </li>
              );
            })}
          </ul>
          <p id={`${listId}-tab`} hidden>
            {t("issues.similar.newTab")}
          </p>
        </section>
      )}
    </div>
  );
}
