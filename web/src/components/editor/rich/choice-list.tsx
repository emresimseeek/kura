import type { Editor, Range } from "@tiptap/core";
import { type ReactNode, useEffect, useRef } from "react";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

/** One line of the menus that open after /, @ and [[. */
export interface Choice {
  id: string;
  label: string;
  detail?: string;
  group?: string;
  icon: ReactNode;
  /** Replaces the typed text in the range. */
  run: (editor: Editor, range: Range) => void;
}

export interface ChoiceListProps {
  id: string;
  title: string;
  choices: Choice[];
  selected: number;
  loading: boolean;
  /** Shown instead of "No results". */
  hint: string | null;
  error: string | null;
  onChoose: (choice: Choice) => void;
}

export const choiceId = (listId: string, index: number) => `${listId}-${index}`;

export function ChoiceList(props: ChoiceListProps) {
  const { id, title, choices, selected, loading, hint, error, onChoose } = props;
  const list = useRef<HTMLDivElement>(null);

  useEffect(() => {
    list.current
      ?.querySelector(`[id="${choiceId(id, selected)}"]`)
      ?.scrollIntoView({ block: "nearest" });
  }, [id, selected]);

  const message = error ?? (loading ? t("common.loading") : (hint ?? t("common.noResults")));
  return (
    <div className="w-72 rounded-lg bg-popover p-1 text-popover-foreground text-sm shadow-md ring-1 ring-foreground/10">
      {choices.length === 0 && (
        <p
          role={error ? "alert" : "status"}
          className={cn("px-2 py-1.5", error ? "text-destructive" : "text-muted-foreground")}
        >
          {message}
        </p>
      )}
      <div
        ref={list}
        id={id}
        role="listbox"
        aria-label={title}
        className="max-h-72 overflow-y-auto overscroll-contain"
      >
        {choices.map((choice, index) => {
          const showGroup = choice.group && choice.group !== choices[index - 1]?.group;
          return (
            <div key={choice.id}>
              {showGroup && (
                <div
                  role="presentation"
                  className={cn(
                    "px-2 py-1 text-muted-foreground text-xs",
                    index > 0 && "mt-1 border-t pt-1.5",
                  )}
                >
                  {choice.group}
                </div>
              )}
              <button
                id={choiceId(id, index)}
                type="button"
                role="option"
                tabIndex={-1}
                aria-selected={index === selected}
                // The cursor stays in the text.
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onChoose(choice)}
                className="flex min-h-8 w-full items-center gap-2 rounded-md px-2 py-1 text-left hover:bg-accent/60 active:bg-foreground/10 aria-selected:bg-accent aria-selected:font-medium [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-muted-foreground"
              >
                {choice.icon}
                <span className="truncate">{choice.label}</span>
                {choice.detail && (
                  <span className="ml-auto max-w-32 shrink-0 truncate font-normal text-muted-foreground text-xs">
                    {choice.detail}
                  </span>
                )}
              </button>
            </div>
          );
        })}
      </div>
    </div>
  );
}
