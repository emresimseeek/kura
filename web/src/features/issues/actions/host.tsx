import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Fragment, useEffect, useEffectEvent, useRef, useState } from "react";
import { toast } from "sonner";
import { useDuplicateIssue } from "@/api/issue-extras";
import { issueQuery, useBulkIssues, useUpdateIssue } from "@/api/issues";
import type { Issue } from "@/api/types";
import { DialogPart } from "@/components/part-boundary";
import { ShortcutKeys } from "@/components/shortcut-keys";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { RemindMenu } from "@/features/planning/remind";
import { useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { trackActivity } from "@/lib/activity";
import { copyText } from "@/lib/clipboard";
import { errorMessage } from "@/lib/errors";
import { lazyPart } from "@/lib/lazy-part";
import { resolveShortLink, resolveShortLinks } from "@/lib/short-link";
import { ariaKeys } from "@/lib/shortcuts";
import { reportFailed } from "../bulk-result";
import { openIssue } from "../open-issue";
import { focusIssue } from "../selection";
import { branchName, issueMarkdown } from "./copy";
import { currentIssues, followIssue, pickIssues } from "./current";
import { useItemMenu } from "./item-menu";
import {
  type ChangeAction,
  type IssueAction,
  type IssueActionId,
  issueActions,
  useIssueActions,
  writableIssues,
} from "./list";
import { findProject } from "./projects";
import {
  type ActionRequest,
  type MenuRequest,
  type Place,
  placeOf,
  serveIssueActions,
} from "./request";
import type { IssueTask } from "./task";

// Loaded with the first action that asks for something, not with the shell.
const IssueTaskView = lazyPart(() => import("./task"));

/** The field of an open issue where the list of a change appears. */
const fields: Record<ChangeAction | "duplicateOf", string> = {
  status: "status_id",
  duplicateOf: "status_id",
  priority: "priority",
  assignee: "assignee_id",
  labels: "label_ids",
  due: "due_date",
  sprint: "sprint_id",
};

/** At the field in the open issue, at the card or row, or in the middle when neither is there. */
function placeFor(issues: Issue[], action?: IssueActionId): Place {
  const id = CSS.escape(issues[0]?.id ?? "");
  const surface =
    issues.length === 1 ? document.querySelector(`[data-issue-surface="${id}"]`) : null;
  const field = action && action in fields ? fields[action as keyof typeof fields] : undefined;
  const place = field && surface?.querySelector(`[data-field="${field}"]`);
  if (place) {
    place.scrollIntoView({ block: "nearest" });
    return placeOf(place);
  }
  if (surface) {
    const { x, y } = placeOf(surface);
    return { x: x + 16, y: Math.max(0, y) + 48, width: 0, height: 0 };
  }
  const item = document.querySelector(`[data-issue="${id}"]`)?.closest("[data-issue-item]");
  const at = item && placeOf(item);
  if (at && at.y + at.height > 0 && at.y < window.innerHeight) return at;
  return { x: window.innerWidth / 2 - 120, y: window.innerHeight / 4, width: 0, height: 0 };
}

/** Runs the actions of issues for the menus, the keys and the command menu. */
export function IssueActionHost() {
  const workspace = useWorkspace();
  const queryClient = useQueryClient();
  const find = findProject(queryClient);
  const navigate = useNavigate();
  const { issue: panelRef } = useSearch({ strict: false });
  const { key: pageKey } = useParams({ strict: false });
  const update = useUpdateIssue();
  const bulk = useBulkIssues();
  const duplicate = useDuplicateIssue();
  const [menu, setMenu] = useState<MenuRequest | null>(null);
  const [task, setTask] = useState<IssueTask | null>(null);
  const returnTo = useRef<Element | null>(null);

  const isOpen = (issue: Issue) => panelRef === issue.id || panelRef === issue.key;
  /** Where the issue is shown now, or beside the current screen. */
  const show = (from: Issue, key: string) => {
    if (pageKey?.toUpperCase() === from.key) {
      void navigate({ to: "/w/$slug/issue/$key", params: { slug: workspace.slug, key } });
    } else {
      openIssue(key);
    }
  };

  const copy = async (text: string | Promise<string>, done: string) => {
    try {
      if (await copyText(text)) toast.success(done);
      else toast.error(t("common.copyFailed"));
    } catch (error) {
      // The issue could not be loaded.
      toast.error(errorMessage(error));
    }
  };
  const issuePath = (issue: Issue) => `/w/${workspace.slug}/issue/${issue.key}`;

  const run = ({ action, issues, at }: ActionRequest) => {
    const [first] = issues;
    if (!first) return;
    const lines = (read: (issue: Issue) => string) => issues.map(read).join("\n");
    switch (action) {
      case "copyLink":
        return void copy(
          issues.length === 1
            ? resolveShortLink(issuePath(first))
            : resolveShortLinks(issues.map(issuePath)),
          t("issues.action.linkCopied"),
        );
      case "copyKey":
        return void copy(
          lines((issue) => issue.key),
          t("issues.action.keyCopied"),
        );
      case "copyTitle":
        return void copy(
          lines((issue) => issue.title),
          t("issues.action.titleCopied"),
        );
      case "copyBranch":
        return void copy(branchName(first), t("issues.action.branchCopied"));
      case "copyMarkdown": {
        const text = trackActivity(
          queryClient
            .fetchQuery(issueQuery(workspace.id, first.id))
            .then(async (issue) => issueMarkdown(issue, await resolveShortLink(issuePath(issue)))),
        );
        return void copy(text, t("issues.action.markdownCopied"));
      }
    }

    const ask = (action: IssueTask["action"], issues: Issue[]) => {
      returnTo.current = document.activeElement;
      setTask({ action, issues, at: at ?? placeFor(issues, action) });
    };
    // Readers are reminded as well.
    if (action === "remind") return ask(action, [first]);

    const writable = writableIssues(issues, find);
    const [only] = writable;
    if (!only) return;
    switch (action) {
      case "duplicate":
        duplicate.mutate(
          { id: only.id },
          {
            onSuccess: (created) => {
              toast(t("extras.duplicate.done", { key: created.key }));
              show(only, created.key);
            },
          },
        );
        return;
      case "archive":
        followIssue(only.id);
        if (writable.length === 1) update.mutate({ id: only.id, archived: true });
        else {
          bulk
            .mutateAsync({ ids: writable.map((issue) => issue.id), action })
            .then(reportFailed, () => {});
        }
        return;
      case "unarchive":
        followIssue(only.id);
        for (const issue of writable) update.mutate({ id: issue.id, archived: false });
        return;
      default:
        ask(action, writable);
    }
  };

  const openMenu = (request: MenuRequest) => {
    if (request.issues.length === 0) return;
    returnTo.current = document.activeElement;
    setMenu(request);
  };

  const serveRun = useEffectEvent(run);
  const serveMenu = useEffectEvent(openMenu);
  useEffect(
    () =>
      serveIssueActions({
        run: (request) => serveRun(request),
        openMenu: (request) => serveMenu(request),
      }),
    [],
  );

  useItemMenu((id, at) => {
    openMenu({ issues: pickIssues(id), at });
    // A mouse gives links no focus in some browsers. Keys belong to this issue afterwards.
    returnTo.current = document.querySelector(`[data-issue="${CSS.escape(id)}"]`);
  });

  const runKey = (action: ChangeAction) => {
    const issues = currentIssues();
    const offered = issueActions(issues, find).flat();
    if (offered.some(({ id }) => id === action)) run({ action, issues });
  };
  useShortcut("status", () => runKey("status"));
  useShortcut("priority", () => runKey("priority"));
  useShortcut("assignee", () => runKey("assignee"));
  useShortcut("labels", () => runKey("labels"));
  useShortcut("due", () => runKey("due"));
  useShortcut("issueMenu", () => {
    const issues = currentIssues();
    openMenu({ issues, at: placeFor(issues) });
  });

  const restoreFocus = (issue: Issue | undefined) => {
    const element = returnTo.current;
    if (element instanceof HTMLElement && element.isConnected && element !== document.body) {
      element.focus({ preventScroll: true });
    } else if (issue) {
      focusIssue(issue.id);
    }
  };

  return (
    <>
      <IssueMenu
        request={menu}
        onClose={() => setMenu(null)}
        onClosed={(chosen) => {
          restoreFocus(menu?.issues[0] ?? chosen?.issues[0]);
          if (chosen) run(chosen);
        }}
      />
      {task && (
        <DialogPart onClose={() => setTask(null)}>
          <IssueTaskView
            task={task}
            onDone={() => {
              setTask(null);
              // Dialogs give the focus back themselves. A click elsewhere has moved it already.
              setTimeout(() => {
                if (document.activeElement === document.body) restoreFocus(task.issues[0]);
              });
            }}
            onTrashed={(issues) => {
              if (issues.some(isOpen)) {
                void navigate({
                  to: ".",
                  search: (previous) => ({ ...previous, issue: undefined }),
                });
              }
            }}
            onTransferred={(issue, moved) => {
              toast(t("issues.transfer.done", { key: moved.key }));
              if (isOpen(issue) || pageKey?.toUpperCase() === issue.key) show(issue, moved.key);
            }}
          />
        </DialogPart>
      )}
    </>
  );
}

interface IssueMenuProps {
  request: MenuRequest | null;
  onClose: () => void;
  /** Runs when the menu is gone, with what was chosen in it. */
  onClosed: (chosen: ActionRequest | null) => void;
}

function IssueMenu({ request, onClose, onClosed }: IssueMenuProps) {
  const chosen = useRef<ActionRequest | null>(null);
  const at = request?.at;
  const isPoint = at?.width === 0;

  return (
    // Always there, because it notices whether a key opened it, which decides on the first focus.
    <DropdownMenu open={request !== null} onOpenChange={(open) => !open && onClose()}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          tabIndex={-1}
          aria-label={t("common.actions")}
          className="pointer-events-none invisible fixed"
          style={{ left: at?.x, top: at?.y, width: at?.width, height: at?.height }}
        />
      </DropdownMenuTrigger>
      {request && (
        <DropdownMenuContent
          // Beside the pointer, so that letting go of the button chooses nothing.
          side={isPoint ? "right" : "bottom"}
          sideOffset={isPoint ? 2 : 4}
          className="w-64 duration-0"
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            const next = chosen.current;
            chosen.current = null;
            onClosed(next);
          }}
        >
          <MenuItems
            issues={request.issues}
            onSelect={(action) => {
              chosen.current = {
                action,
                issues: request.issues,
                at: isPoint ? request.at : undefined,
              };
            }}
          />
        </DropdownMenuContent>
      )}
    </DropdownMenu>
  );
}

function MenuItems({
  issues,
  onSelect,
}: {
  issues: Issue[];
  onSelect: (action: IssueActionId) => void;
}) {
  const groups = useIssueActions(issues);
  const [first] = issues;
  return (
    <>
      <DropdownMenuLabel className="tabular-nums">
        {issues.length > 1 ? t("issues.bulk.selected", { count: issues.length }) : first?.key}
      </DropdownMenuLabel>
      {groups.map((group, index) => (
        <Fragment key={group[0]?.id}>
          {index > 0 && <DropdownMenuSeparator />}
          {group.map((action) =>
            action.id === "remind" && first ? (
              // The usual days are one step away. Another day opens the same form as the command.
              <RemindMenu
                key={action.id}
                about={{ kind: "issue", id: first.id }}
                onOther={() => onSelect(action.id)}
              />
            ) : (
              <ActionItem key={action.id} action={action} onSelect={() => onSelect(action.id)} />
            ),
          )}
        </Fragment>
      ))}
    </>
  );
}

function ActionItem({ action, onSelect }: { action: IssueAction; onSelect: () => void }) {
  const { label, icon: Icon, shortcut, destructive } = action;
  return (
    <DropdownMenuItem
      variant={destructive ? "destructive" : "default"}
      aria-keyshortcuts={shortcut && ariaKeys(shortcut)}
      onSelect={onSelect}
    >
      <Icon aria-hidden="true" />
      <span className="truncate">{label}</span>
      {shortcut && <ShortcutKeys id={shortcut} decorative className="ml-auto" />}
    </DropdownMenuItem>
  );
}
