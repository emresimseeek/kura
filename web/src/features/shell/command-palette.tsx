import { useNavigate, useParams } from "@tanstack/react-router";
import {
  BookOpen,
  CircleUserRound,
  FileText,
  FolderKanban,
  Hand,
  History,
  House,
  Inbox,
  Keyboard,
  ListTodo,
  LogOut,
  MessageSquare,
  MessagesSquare,
  Search,
  Settings,
  SquareCheck,
  SquarePen,
  Trash2,
  Undo2,
} from "lucide-react";
import { type ReactNode, useRef, useState } from "react";
import { useChangeLook, useSignOut } from "@/api/account";
import { useCanUndo } from "@/api/last-change";
import { useWorkspaceAccess } from "@/api/members";
import { useSearchResults } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type { SearchResult } from "@/api/types";
import { StatusIcon } from "@/components/issue-icons";
import { HitTitle, Marked } from "@/components/marked";
import { ProjectIcon } from "@/components/project-icon";
import { ShortcutKeys } from "@/components/shortcut-keys";
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandShortcut,
} from "@/components/ui/command";
import {
  currentIssues,
  openIssue,
  runIssueAction,
  useIssueActions,
  useUndoLast,
} from "@/features/issues";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import type { ShortcutId } from "@/lib/shortcuts";
import { commandFilter } from "@/lib/text";
import { modes } from "@/lib/theme";
import { projectViews } from "./project-views";
import { useWorkspace } from "./scope";
import { openShortcuts } from "./shortcut-list";
import { themeIcons } from "./user-menu";

interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onNewIssue: (title?: string) => void;
}

export function CommandPalette({ open, onOpenChange, onNewIssue }: CommandPaletteProps) {
  const afterwards = useRef<() => void>(undefined);
  return (
    <CommandDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t("common.palette.title")}
      description={t("common.palette.description")}
      className="sm:max-w-xl"
      onCloseAutoFocus={() => {
        // Once the focus is back where it was.
        if (afterwards.current) setTimeout(afterwards.current);
        afterwards.current = undefined;
      }}
    >
      <PaletteContent
        onClose={() => onOpenChange(false)}
        onCloseThen={(run) => {
          afterwards.current = run;
          onOpenChange(false);
        }}
        onNewIssue={onNewIssue}
      />
    </CommandDialog>
  );
}

const resultIcons = { issue: SquareCheck, page: FileText, comment: MessageSquare };
const isIssueNumber = (value: string) => /^#?\d+$/.test(value);
const canSearch = (value: string) => value.length >= 2 || isIssueNumber(value);

interface PaletteContentProps {
  onClose: () => void;
  /** For actions that go on where the focus was before. */
  onCloseThen: (run: () => void) => void;
  onNewIssue: (title?: string) => void;
}

function PaletteContent({ onClose, onCloseThen, onNewIssue }: PaletteContentProps) {
  // Taken while the focus is still where it was.
  const [issues] = useState(currentIssues);
  const issueActions = useIssueActions(issues).flat();
  const [text, setText] = useState("");
  const query = useDebounced(text.trim(), 80);
  // What is typed can be the title of a new issue, unless it only looks for the command. It is
  // offered below the results: alone in the list it would be chosen before they come.
  const typed = text.trim();
  const isCommand = commandFilter(t("common.palette.newIssue"), typed) > 0;
  const title = isCommand || typed.length < 2 || query.length < 2 ? "" : typed;
  const workspace = useWorkspace();
  const access = useWorkspaceAccess(workspace);
  const { projectKey } = useParams({ strict: false });
  const projects = useProjects(workspace.id);
  const current = projects.data?.find((project) => project.key === projectKey);
  const navigate = useNavigate();
  const signOut = useSignOut();
  const changeLook = useChangeLook();
  const undo = useUndoLast();
  const canUndo = useCanUndo();
  // The router fills a page that is not named here with the one that is open, which may be of another wiki.
  const params = { slug: workspace.slug, pageId: undefined };

  const searchable = canSearch(query);
  // Searches the open project first for numbers and keys while keeping text hits in it.
  // The last entry looks in the whole workspace.
  const results = useSearchResults(
    workspace.id,
    { q: query, project_id: current?.id, prefer_project_id: current?.id },
    isIssueNumber(query) ? 1 : 2,
  );
  const hits = (searchable && results.data?.slice(0, 8)) || [];
  const hitValue = (hit: SearchResult) => `result-${hit.kind}-${hit.id}`;
  const hitValues = hits.map(hitValue);
  // The best match is selected, also when it comes late, until something else is chosen.
  const [chosen, setChosen] = useState("");
  const best = searchable ? (hitValues[0] ?? "all-results") : "";
  const isGone = chosen === "" || (chosen.startsWith("result-") && !hitValues.includes(chosen));
  const selected = isGone ? best : chosen;

  const openResult = (result: SearchResult) => {
    const pageId = result.kind === "page" ? result.id : result.page_id;
    if (pageId) void navigate({ to: "/p/$id", params: { id: pageId } });
    else openIssue(result.key ?? result.issue_id ?? result.id);
  };

  const item = (label: string, icon: ReactNode, run: () => void, shortcut?: ShortcutId) => (
    <CommandItem
      key={label}
      value={label}
      onSelect={() => {
        onClose();
        run();
      }}
    >
      {icon}
      <span className="truncate">{label}</span>
      {shortcut && (
        <CommandShortcut>
          <ShortcutKeys id={shortcut} decorative />
        </CommandShortcut>
      )}
    </CommandItem>
  );

  return (
    <Command
      filter={commandFilter}
      loop
      value={selected}
      // The list itself goes to its first entry when the text changes. That is no choice.
      onValueChange={(value) => setChosen(value === best ? "" : value)}
    >
      <CommandInput
        value={text}
        onValueChange={setText}
        placeholder={t("common.palette.placeholder")}
        aria-label={t("common.palette.placeholder")}
      />
      <CommandList className="max-h-96">
        {!canSearch(typed) && <CommandEmpty>{t("common.noResults")}</CommandEmpty>}
        {searchable && (
          <CommandGroup heading={t("common.palette.results")} forceMount>
            {results.isError && (
              <p role="alert" className="px-2 py-1.5 text-destructive">
                {errorMessage(results.error)}
              </p>
            )}
            {results.isSuccess && !results.isPlaceholderData && hits.length === 0 && (
              <p role="status" className="px-2 py-1.5 text-muted-foreground">
                {t("common.noResults")}
              </p>
            )}
            {hits.map((result) => {
              const Icon = resultIcons[result.kind];
              const project = projects.data?.find((item) => item.id === result.project_id);
              const status = project?.statuses.find((item) => item.id === result.status_id);
              return (
                <CommandItem
                  key={`${result.kind}-${result.id}`}
                  value={hitValue(result)}
                  forceMount
                  className="items-start"
                  onSelect={() => {
                    onClose();
                    openResult(result);
                  }}
                >
                  <Icon aria-label={t(`common.palette.${result.kind}`)} className="mt-0.5" />
                  {/* A page has no key and no status. Their places stay, so that titles line up. */}
                  <span className="min-w-16 shrink-0 text-muted-foreground text-xs/5 tabular-nums">
                    {result.key}
                  </span>
                  <span className="mt-0.5 flex size-4 shrink-0">
                    {status && <StatusIcon status={status} decorative />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <HitTitle hit={result} />
                    {result.passage && (
                      <span className="block wrap-anywhere text-muted-foreground text-xs">
                        <Marked parts={result.passage} />
                      </span>
                    )}
                  </span>
                </CommandItem>
              );
            })}
            <CommandItem
              value="all-results"
              forceMount
              onSelect={() => {
                onClose();
                void navigate({ to: "/w/$slug/search", params, search: { q: query } });
              }}
            >
              <Search aria-hidden="true" />
              <span className="truncate">
                {t(current ? "common.palette.everywhere" : "common.palette.all", { query })}
              </span>
            </CommandItem>
          </CommandGroup>
        )}
        {issues.length > 0 && (
          <CommandGroup
            heading={
              issues.length > 1
                ? t("issues.bulk.selected", { count: issues.length })
                : issues[0]?.key
            }
          >
            {issueActions.map(({ id, label, icon: Icon, shortcut }) => (
              <CommandItem
                key={id}
                value={`issue-${id}`}
                keywords={[label]}
                onSelect={() => onCloseThen(() => runIssueAction({ action: id, issues }))}
              >
                <Icon aria-hidden="true" />
                <span className="truncate">{label}</span>
                {shortcut && (
                  <CommandShortcut>
                    <ShortcutKeys id={shortcut} decorative />
                  </CommandShortcut>
                )}
              </CommandItem>
            ))}
          </CommandGroup>
        )}
        {access.write && (
          <CommandGroup heading={t("common.palette.actions")} forceMount={title !== ""}>
            {title ? (
              <CommandItem
                value="new-issue-with-title"
                forceMount
                onSelect={() => {
                  onClose();
                  onNewIssue(title);
                }}
              >
                <SquarePen aria-hidden="true" />
                <span className="truncate">{t("common.palette.newIssueTitled", { title })}</span>
              </CommandItem>
            ) : (
              item(
                t("common.palette.newIssue"),
                <SquarePen aria-hidden="true" />,
                () => onNewIssue(),
                "newIssue",
              )
            )}
            {canUndo &&
              item(t("shortcuts.undo"), <Undo2 aria-hidden="true" />, () => undo(), "undo")}
          </CommandGroup>
        )}
        <CommandGroup heading={t("common.palette.go")}>
          {current &&
            projectViews(current).map((view) =>
              item(
                `${current.name} › ${t(view.label)}`,
                <view.icon aria-hidden="true" />,
                () => {
                  void navigate({ to: view.to, params: { ...params, projectKey: current.key } });
                },
                view.shortcut,
              ),
            )}
          {item(
            t("common.nav.home"),
            <House aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug", params }),
            "goHome",
          )}
          {item(
            t("common.nav.projects"),
            <FolderKanban aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/projects", params }),
            "goProjects",
          )}
          {item(
            t("common.nav.inbox"),
            <Inbox aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/inbox", params }),
            "goInbox",
          )}
          {item(
            t("common.nav.needsYou"),
            <Hand aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/needs-you", params }),
            "goNeedsYou",
          )}
          {item(
            t("common.nav.conversations"),
            <MessagesSquare aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/conversations", params }),
            "goConversations",
          )}
          {item(
            t("common.nav.myIssues"),
            <CircleUserRound aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/my-issues", params }),
            "goMyIssues",
          )}
          {item(
            t("common.nav.allIssues"),
            <ListTodo aria-hidden="true" />,
            () => void navigate({ to: "/w/$slug/issues", params }),
            "goAllIssues",
          )}
          {access.limited === false &&
            item(
              t("common.nav.workspaceWiki"),
              <BookOpen aria-hidden="true" />,
              () => {
                void navigate({ to: "/w/$slug/wiki/{-$pageId}", params });
              },
              current ? undefined : "goWiki",
            )}
          {item(
            t("common.nav.activity"),
            <History aria-hidden="true" />,
            () => {
              void navigate({ to: "/w/$slug/activity", params });
            },
            "goActivity",
          )}
          {item(t("common.nav.trash"), <Trash2 aria-hidden="true" />, () => {
            void navigate({ to: "/w/$slug/trash", params });
          })}
          {item(t("common.nav.settings"), <Settings aria-hidden="true" />, () => {
            void navigate({ to: "/settings/profile" });
          })}
        </CommandGroup>
        <CommandGroup heading={t("common.nav.projects")}>
          {projects.data?.map((project) => (
            <CommandItem
              key={project.id}
              value={project.id}
              keywords={[project.name, project.key]}
              onSelect={() => {
                onClose();
                void navigate({
                  to: "/w/$slug/p/$projectKey",
                  params: { ...params, projectKey: project.key },
                });
              }}
            >
              <ProjectIcon project={project} />
              <span className="truncate">{project.name}</span>
              <CommandShortcut>{project.key}</CommandShortcut>
            </CommandItem>
          ))}
        </CommandGroup>
        <CommandGroup heading={t("common.theme.label")}>
          {modes.map((mode) => {
            const Icon = themeIcons[mode];
            const label = `${t("common.theme.label")}: ${t(`common.theme.${mode}`)}`;
            return item(label, <Icon aria-hidden="true" />, () => changeLook({ mode }));
          })}
          {item(t("shortcuts.title"), <Keyboard aria-hidden="true" />, openShortcuts, "shortcuts")}
          {item(t("common.user.signOut"), <LogOut aria-hidden="true" />, () => signOut.mutate())}
        </CommandGroup>
      </CommandList>
    </Command>
  );
}
