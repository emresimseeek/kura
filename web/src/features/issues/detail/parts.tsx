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
import { innerRowClass, Section as PageSection } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { UserAvatar } from "@/components/user-avatar";
import { PartRow } from "@/features/issue-extras";
import { useWorkspace } from "@/features/shell";
import { fieldPlace } from "@/features/standards/jump";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import type { Lookup } from "../lookup";
import { OwnerName, PanelLink } from "../marks";
import { factClass, factLabelClass } from "../measures";

/** An issue opens beside another screen or as a page of its own. */
export type Surface = "panel" | "page";
export const SurfaceContext = createContext<Surface>("page");

/** In a form the values of an issue look like its other fields: with a border, on its edges. */
export const BoxedContext = createContext(false);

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

/** A part of an issue. Beside another screen its heading ranks one lower. */
export function Section(props: Omit<ComponentProps<typeof PageSection>, "level">) {
  return <PageSection level={use(SurfaceContext) === "page" ? 2 : 3} {...props} />;
}

interface PropertyProps {
  label: string;
  /** What a standard calls the field, so that its checklist and changes by key can lead here. */
  field?: string;
  children: ReactNode;
}

export function Property({ label, field, children }: PropertyProps) {
  return (
    <div className={factClass} {...(field && fieldPlace(field))}>
      <span aria-hidden="true" title={label} className={factLabelClass}>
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
  /** Stands there while nothing is chosen, instead of "None". */
  offer?: string;
  icon?: ReactNode;
  editable: boolean;
  /** Keeps avatar and custom single-line content on one row. */
  nowrap?: boolean;
}

/** The value of a property: a button that opens a picker, or plain text without write access. */
export function Value({
  label,
  text,
  offer,
  icon,
  editable,
  nowrap,
  children,
  className,
  ...props
}: ValueProps) {
  const boxed = use(BoxedContext);
  const shown = text ?? offer ?? t("common.none");
  const content = children ?? (
    <>
      {icon}
      <span className={cn("truncate", text === null && "text-muted-foreground")}>{shown}</span>
    </>
  );
  if (!editable) {
    return (
      <div
        className={cn(
          "flex min-h-8 min-w-0 items-center gap-1.5",
          children && !nowrap && "flex-wrap",
        )}
      >
        <span className="sr-only">{label}:</span>
        {content}
      </div>
    );
  }
  return (
    <Button
      type="button"
      variant={boxed ? "outline" : "ghost"}
      edge={boxed ? undefined : "start"}
      aria-label={`${label}: ${shown}`}
      className={cn(
        "h-auto min-h-8 min-w-0 justify-start py-1 font-normal",
        boxed ? "w-full border-input" : "w-[calc(100%+2*var(--pull))]",
        className,
      )}
      {...props}
    >
      {content}
    </Button>
  );
}

/**
 * On a phone a field is as large as the text around it until it is used. Browsers there zoom into
 * a smaller one that has the focus.
 */
export const calmFieldClass = "text-sm focus:text-base md:focus:text-sm";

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
  const boxed = use(BoxedContext);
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
      className={
        boxed
          ? calmFieldClass
          : `${calmFieldClass} pull-start w-[calc(100%+2*var(--pull))] border-transparent [--pull:11px] hover:border-input dark:bg-transparent`
      }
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
    <div className="grid min-w-0 flex-1 grid-cols-1">
      {field}
      {tried && invalid && (
        <p id={errorId} role="alert" className="py-1 text-destructive text-xs">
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
  /** Says how the issue is related. */
  kind?: string;
  removeLabel?: string;
  removePending?: boolean;
  onRemove?: () => void;
}

/** One line for a sub-issue or a linked issue. */
export function RelatedIssue({
  issue,
  lookup,
  kind,
  removeLabel,
  removePending,
  onRemove,
}: RelatedIssueProps) {
  const status = lookup.status(issue);
  const icon = status && <StatusIcon status={status} />;
  const key = (
    <span className="min-w-16 shrink-0 text-muted-foreground text-xs tabular-nums">
      {issue.key}
    </span>
  );
  const title = (
    <IssueLink
      issueKey={issue.key}
      className={cn(
        "min-w-0 flex-1 truncate after:absolute after:inset-0",
        issue.resolved_at !== null && "text-muted-foreground",
      )}
    >
      {issue.title}
    </IssueLink>
  );
  const end = (
    <>
      <OwnerName id={issue.assignee_id} lookup={lookup} className="hidden shrink-0 sm:inline" />
      <UserAvatar user={lookup.user(issue.assignee_id)} size="sm" />
      {onRemove && (
        <IconButton
          size="icon-xs"
          edge="end"
          label={removeLabel ?? t("common.delete")}
          pending={removePending}
          className="relative z-10 text-muted-foreground print:hidden"
          onClick={onRemove}
        >
          <X aria-hidden="true" />
        </IconButton>
      )}
    </>
  );
  if (kind) {
    return (
      <PartRow icon={icon} kind={kind} detail={key} end={end}>
        {title}
      </PartRow>
    );
  }
  return (
    <li className={cn(innerRowClass, "relative")}>
      {icon}
      {key}
      {title}
      {end}
    </li>
  );
}
