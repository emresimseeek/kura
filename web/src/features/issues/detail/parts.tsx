import { Link } from "@tanstack/react-router";
import { X } from "lucide-react";
import {
  type ComponentProps,
  createContext,
  type ReactNode,
  use,
  useId,
  useRef,
  useState,
} from "react";
import type { Issue } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { StatusIcon } from "@/components/issue-icons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { UserAvatar } from "@/components/user-avatar";
import { useWorkspace } from "@/features/shell";
import { fieldPlace } from "@/features/standards/jump";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { PanelLink } from "../marks";

/** An issue opens beside another screen or as a page of its own. */
export type Surface = "panel" | "page";
export const SurfaceContext = createContext<Surface>("page");

/** Leads to another issue without leaving the panel or the page. */
export function IssueLink({
  issueKey,
  ...props
}: { issueKey: string } & Omit<ComponentProps<"a">, "href">) {
  const surface = use(SurfaceContext);
  const workspace = useWorkspace();
  if (surface === "panel") return <PanelLink issueKey={issueKey} {...props} />;
  return (
    <Link to="/w/$slug/issue/$key" params={{ slug: workspace.slug, key: issueKey }} {...props} />
  );
}

interface SectionProps {
  title: string;
  /** Shown next to the title, for example how many files there are. */
  detail?: ReactNode;
  action?: ReactNode;
  children?: ReactNode;
}

export function Section({ title, detail, action, children }: SectionProps) {
  const id = useId();
  const Heading = use(SurfaceContext) === "page" ? "h2" : "h3";
  return (
    <section aria-labelledby={id} className="grid grid-cols-1 gap-1.5">
      <div className="flex min-h-7 items-center gap-2">
        <Heading id={id} className="font-medium">
          {title}
        </Heading>
        {detail !== undefined && (
          <span className="text-muted-foreground text-xs tabular-nums">{detail}</span>
        )}
        {action && <div className="ml-auto flex items-center gap-1">{action}</div>}
      </div>
      {children}
    </section>
  );
}

interface PropertyProps {
  label: string;
  /** What a standard calls the field, so that its checklist and changes by key can lead here. */
  field?: string;
  children: ReactNode;
}

export function Property({ label, field, children }: PropertyProps) {
  return (
    <div className="flex min-h-8 items-start gap-2" {...(field && fieldPlace(field))}>
      <span aria-hidden="true" className="w-28 shrink-0 truncate pt-1.5 text-muted-foreground">
        {label}
      </span>
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

interface ValueProps extends Omit<ComponentProps<typeof Button>, "value"> {
  label: string;
  /** Null shows that nothing is chosen. */
  text: string | null;
  icon?: ReactNode;
  editable: boolean;
}

/** The value of a property: a button that opens a picker, or plain text without write access. */
export function Value({ label, text, icon, editable, children, className, ...props }: ValueProps) {
  const shown = text ?? t("common.none");
  const content = children ?? (
    <>
      {icon}
      <span className={cn("truncate", text === null && "text-muted-foreground")}>{shown}</span>
    </>
  );
  if (!editable) {
    return (
      <div className="flex min-h-8 min-w-0 flex-wrap items-center gap-1.5 px-2.5">
        <span className="sr-only">{label}:</span>
        {content}
      </div>
    );
  }
  return (
    <Button
      type="button"
      variant="ghost"
      aria-label={`${label}: ${shown}`}
      className={cn("h-auto min-h-8 w-full min-w-0 justify-start py-1 font-normal", className)}
      {...props}
    >
      {content}
    </Button>
  );
}

interface InlineInputProps {
  label: string;
  value: string;
  onSave: (value: string) => void;
  type?: "text" | "url";
  numeric?: boolean;
  /** The empty text cannot be saved. */
  required?: boolean;
  placeholder?: string;
  id?: string;
}

/** Looks like text until it is used. Enter and leaving the field save, Esc puts the value back. */
export function InlineInput({
  label,
  value,
  onSave,
  type = "text",
  numeric = false,
  required = false,
  placeholder,
  id,
}: InlineInputProps) {
  const [text, setText] = useState<string | null>(null);
  const [tried, setTried] = useState(false);
  const errorId = useId();
  const input = useRef<HTMLInputElement>(null);
  const invalid = text !== null && !isValid(text, { type, numeric, required });

  const finish = () => {
    setTried(invalid);
    if (text === null || invalid) return;
    if (text.trim() !== value) onSave(text.trim());
    setText(null);
  };

  const field = (
    <Input
      ref={input}
      id={id}
      type={type}
      inputMode={numeric ? "decimal" : undefined}
      aria-label={label}
      aria-invalid={invalid}
      aria-describedby={tried && invalid ? errorId : undefined}
      placeholder={placeholder ?? t("common.none")}
      value={text ?? value}
      className="border-transparent hover:border-input dark:bg-transparent"
      onChange={(event) => setText(event.target.value)}
      onBlur={finish}
      onKeyDown={(event) => {
        if (event.nativeEvent.isComposing) return;
        if (event.key === "Enter") {
          event.preventDefault();
          finish();
        }
        if (event.key === "Escape") {
          event.preventDefault();
          setText(null);
        }
      }}
    />
  );
  const problem = !text?.trim() ? "empty" : numeric ? "number" : "url";
  return (
    <div className="grid min-w-0 flex-1">
      {field}
      {tried && invalid && (
        <p id={errorId} role="alert" className="px-2.5 py-1 text-destructive text-xs">
          {t(`issues.fields.invalid.${problem}`)}
        </p>
      )}
    </div>
  );
}

/** Reads a number the way people type it, with a comma or a point. */
export function readNumber(text: string): number {
  return Number(text.trim().replace(",", "."));
}

function isValid(
  text: string,
  { type, numeric, required }: { type: "text" | "url"; numeric: boolean; required: boolean },
): boolean {
  if (!text.trim()) return !required;
  if (numeric) return Number.isFinite(readNumber(text));
  return type !== "url" || /^https?:\/\/[^\s/]+/i.test(text.trim());
}

interface RelatedIssueProps {
  issue: Issue;
  lookup: Lookup;
  /** Says how the issue is related, in front of it. */
  prefix?: ReactNode;
  removeLabel?: string;
  onRemove?: () => void;
}

/** One line for a sub-issue or a linked issue. */
export function RelatedIssue({ issue, lookup, prefix, removeLabel, onRemove }: RelatedIssueProps) {
  const status = lookup.status(issue);
  return (
    <li className="group/related relative flex h-8 items-center gap-2 rounded-md px-1.5 hover:bg-muted/60">
      {prefix}
      {status && <StatusIcon status={status} />}
      <span className="shrink-0 text-muted-foreground text-xs tabular-nums">{issue.key}</span>
      <IssueLink
        issueKey={issue.key}
        className={cn(
          "min-w-0 flex-1 truncate after:absolute after:inset-0",
          issue.resolved_at !== null && "text-muted-foreground",
        )}
      >
        {issue.title}
      </IssueLink>
      {issue.assignee_id && <UserAvatar user={lookup.user(issue.assignee_id)} size="sm" />}
      {onRemove && (
        <IconButton
          size="icon-xs"
          label={removeLabel ?? t("common.delete")}
          className="relative z-10 text-muted-foreground"
          onClick={onRemove}
        >
          <X aria-hidden="true" />
        </IconButton>
      )}
    </li>
  );
}
