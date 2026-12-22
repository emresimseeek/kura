import { ListTodo } from "lucide-react";
import type { CustomField, StandardMissing } from "@/api/types";
import { t } from "@/i18n";
import { doneGapText, standardFieldName } from "@/lib/standard-fields";
import { cn } from "@/lib/utils";

/** What people call something that is missing. */
export function missingName(item: StandardMissing, fields: CustomField[] = []): string {
  if (item.kind === "section") return item.name;
  if (item.kind === "done") return doneGapText(item);
  return standardFieldName(item.name, fields) ?? t("standards.field.unknown");
}

interface ChecklistProps {
  missing: StandardMissing[];
  /** The custom fields of the project, for their names. */
  fields?: CustomField[];
  /** Left out for people who cannot change anything here. */
  onJump?: (item: StandardMissing) => void;
  /** Says so when nothing is missing, instead of showing nothing. */
  showComplete?: boolean;
  /** After an attempt that was refused. */
  urgent?: boolean;
  className?: string;
}

/** One quiet line with what the standard still asks for. Every name leads to its place. */
export function Checklist({
  missing,
  fields,
  onJump,
  showComplete,
  urgent,
  className,
}: ChecklistProps) {
  if (missing.length === 0 && !showComplete) return null;
  return (
    <section
      aria-label={t("standards.check.label")}
      className={cn("flex items-start gap-1.5 text-muted-foreground text-xs", className)}
    >
      <ListTodo aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
      {missing.length === 0 ? (
        <p className="py-0.5">{t("standards.check.complete")}</p>
      ) : (
        <div className="flex min-w-0 flex-wrap gap-x-2">
          <span
            role={urgent ? "alert" : undefined}
            className={cn("py-0.5", urgent && "text-destructive")}
          >
            {t("standards.check.missing")}
          </span>
          <ul className="contents">
            {missing.map((item) => {
              const name = missingName(item, fields);
              return (
                <li key={`${item.kind}:${item.name}`} className="min-w-0">
                  {onJump ? (
                    <button
                      type="button"
                      aria-label={t("standards.check.jump", { name })}
                      onClick={() => onJump(item)}
                      className="max-w-full truncate rounded-sm py-0.5 text-foreground underline decoration-foreground/40 underline-offset-2 outline-none hover:decoration-foreground focus-visible:ring-2 focus-visible:ring-ring active:text-muted-foreground"
                    >
                      {name}
                    </button>
                  ) : (
                    <span className="block truncate py-0.5">{name}</span>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </section>
  );
}
