import { useQueryClient } from "@tanstack/react-query";
import { Link, useLocation, useNavigate, useSearch } from "@tanstack/react-router";
import { MessagesSquare, SlidersHorizontal } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { useConversationMessages, useConversations, useQuestionDetail } from "@/api/conversations";
import { keys } from "@/api/keys";
import { useMembers } from "@/api/members";
import { useProjects } from "@/api/projects";
import type { Conversation, ConversationTab, MemberUser } from "@/api/types";
import { canManageWorkspace } from "@/api/workspaces";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { IconButton } from "@/components/icon-button";
import { ShareButton } from "@/components/share-button";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { TopBar, useWorkspace } from "@/features/shell";
import { useShortcut } from "@/hooks/use-shortcut";
import { t } from "@/i18n";
import { readDraft } from "@/lib/drafts";
import { currentSharePath } from "@/lib/short-link";
import { cn } from "@/lib/utils";
import {
  ConversationDetailPane,
  ConversationHeaderActions,
  ConversationHeaderTitle,
} from "../conversation-detail";
import { ConversationListPane, conversationSenderLabel } from "../conversation-list";

function parseTab(raw: unknown, tabs: readonly ConversationTab[]): ConversationTab {
  return tabs.find((tab) => tab === raw) ?? "you";
}

const ownTabs: readonly ConversationTab[] = ["you", "others", "finished"];
const adminTabs: readonly ConversationTab[] = [...ownTabs, "all"];

interface SearchPatch {
  tab?: ConversationTab;
  id?: string | undefined;
  project?: string | undefined;
  with?: string | undefined;
  from?: string | undefined;
  to?: string | undefined;
}

const noFilters = { project: undefined, with: undefined, from: undefined, to: undefined };
const peopleFilters = ["with", "from", "to"] as const;

export default function ConversationsRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as {
    tab?: string;
    id?: string;
    project?: string;
    with?: string;
    from?: string;
    to?: string;
  };
  const tabs = canManageWorkspace(workspace) ? adminTabs : ownTabs;
  const tab = parseTab(search.tab, tabs);
  const selectedId = search.id || undefined;
  const projectFilter = search.project || undefined;
  const withFilter = search.with || undefined;
  const fromFilter = search.from || undefined;
  const toFilter = search.to || undefined;
  const [filterOpen, setFilterOpen] = useState(false);

  const list = useConversations(workspace.id, {
    tab,
    project_id: projectFilter,
    with: withFilter,
    from: fromFilter,
    to: toFilter,
  });
  const projects = useProjects(workspace.id, { archived: true }).data ?? [];
  const members = useMembers(workspace.id).data ?? [];
  const allUsers = useMemo(() => members.map((m) => m.user), [members]);
  const usersById = useMemo(() => new Map(allUsers.map((u) => [u.id, u])), [allUsers]);
  const findUser = (id: string | null | undefined): MemberUser | undefined =>
    id ? usersById.get(id) : undefined;
  const projectsById = useMemo(() => new Map(projects.map((p) => [p.id, p])), [projects]);

  const items = useMemo(
    () => list.data?.pages.flatMap((page) => page.items) ?? [],
    [list.data?.pages],
  );
  const counts = list.data?.pages[0]?.counts ?? { you: 0, others: 0 };
  const selectedItem = selectedId ? items.find((item) => item.id === selectedId) : undefined;

  // For phone header when a conversation is opened directly by link.
  const isMessages = Boolean(selectedId?.startsWith("m:"));
  const selectedMessages = useConversationMessages(isMessages ? selectedId : undefined);
  const selectedQuestion = useQuestionDetail(!isMessages ? selectedId : undefined);

  const sentByMeRef = useRef<Set<string>>(new Set());
  const selectedIdRef = useRef(selectedId);
  selectedIdRef.current = selectedId;
  const prevItemRef = useRef<Map<string, Conversation>>(new Map());
  const [keptId, setKeptId] = useState<string | undefined>(undefined);

  // Keep a question open when someone else settles it while the user has an unsent draft.
  useEffect(() => {
    if (!list.data || tab !== "you") return;
    const current = new Map(items.map((item) => [item.id, item]));
    if (selectedId && !current.has(selectedId) && !sentByMeRef.current.has(selectedId)) {
      const prev = prevItemRef.current.get(selectedId);
      if (prev?.type === "question") {
        const draft = readDraft<string>(`${account.id}.answer.${selectedId}`);
        if (draft?.trim()) setKeptId(selectedId);
      }
    }
    prevItemRef.current = current;
  }, [account.id, items, list.data, selectedId, tab]);

  const buildSearch = (patch: SearchPatch) => {
    const nextTab = patch.tab ?? tab;
    const nextId = "id" in patch ? patch.id : selectedId;
    const nextProject = "project" in patch ? patch.project : projectFilter;
    const nextWith = "with" in patch ? patch.with : withFilter;
    const nextFrom = "from" in patch ? patch.from : fromFilter;
    const nextTo = "to" in patch ? patch.to : toFilter;
    return {
      ...(nextTab !== "you" ? { tab: nextTab } : {}),
      ...(nextId ? { id: nextId } : {}),
      ...(nextProject ? { project: nextProject } : {}),
      ...(nextWith ? { with: nextWith } : {}),
      ...(nextFrom ? { from: nextFrom } : {}),
      ...(nextTo ? { to: nextTo } : {}),
    };
  };

  const updateSearch = (patch: SearchPatch) => {
    void navigate({
      to: "/w/$slug/conversations",
      params: { slug: workspace.slug },
      search: buildSearch(patch),
      replace: false,
    });
  };

  // On desktop, auto-select the first conversation when none is chosen (except keep empty list clean).
  const isWide =
    typeof window !== "undefined" ? window.matchMedia("(min-width: 1024px)").matches : true;
  useEffect(() => {
    if (!isWide || selectedId || keptId || list.isPending || items.length === 0) return;
    void navigate({
      to: "/w/$slug/conversations",
      params: { slug: workspace.slug },
      search: {
        ...(tab !== "you" ? { tab } : {}),
        id: items[0]?.id,
        ...(projectFilter ? { project: projectFilter } : {}),
        ...(withFilter ? { with: withFilter } : {}),
        ...(fromFilter ? { from: fromFilter } : {}),
        ...(toFilter ? { to: toFilter } : {}),
      },
      replace: true,
    });
  }, [
    fromFilter,
    isWide,
    items,
    keptId,
    list.isPending,
    navigate,
    projectFilter,
    selectedId,
    tab,
    toFilter,
    withFilter,
    workspace.slug,
  ]);

  const step = (by: number) => {
    if (items.length === 0) return;
    const index = items.findIndex((item) => item.id === selectedId);
    const nextIdx = index < 0 ? 0 : Math.min(items.length - 1, Math.max(0, index + by));
    const target = items[nextIdx];
    if (target) updateSearch({ id: target.id });
  };
  useShortcut("nextConversation", () => step(1), { enabled: items.length > 0 });
  useShortcut("previousConversation", () => step(-1), { enabled: items.length > 0 });

  const handleBeforeSettle = (id: string) => {
    sentByMeRef.current.add(id);
  };
  const handleSettled = (id: string) => {
    setKeptId((cur) => (cur === id ? undefined : cur));
    void queryClient.invalidateQueries({ queryKey: keys.conversations(workspace.id) });
    void queryClient.invalidateQueries({ queryKey: keys.needsYou(workspace.id) });
    // Whoever went on to another conversation in the meantime stays there.
    if (tab === "you" && selectedIdRef.current === id) {
      const idx = items.findIndex((item) => item.id === id);
      const next = items[idx + 1] ?? items[idx - 1];
      updateSearch({ id: next?.id });
    }
  };

  const hasFilters = Boolean(projectFilter || withFilter || fromFilter || toFilter);
  const people = { with: withFilter, from: fromFilter, to: toFilter };
  const mobileDetailOpen = Boolean(selectedId);
  const sharePath = useLocation({
    select: (location) => currentSharePath(location.pathname, location.searchStr),
  });
  const shareButton = <ShareButton path={sharePath} />;

  const filterButton = (
    <Popover open={filterOpen} onOpenChange={setFilterOpen}>
      <PopoverTrigger asChild>
        <IconButton
          label={t("conversations.filter.label")}
          className={cn("relative", hasFilters && "text-foreground")}
        >
          <SlidersHorizontal aria-hidden="true" />
          {hasFilters && (
            <span
              aria-hidden="true"
              className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-primary"
            />
          )}
        </IconButton>
      </PopoverTrigger>
      <PopoverContent align="end" className="grid w-72 gap-3 p-3">
        <div className="grid gap-1.5">
          <span className="font-medium text-muted-foreground text-xs">
            {t("conversations.filter.project")}
          </span>
          <Choice
            label={t("conversations.filter.project")}
            value={projectFilter ?? "all"}
            onChange={(value) =>
              updateSearch({ project: value === "all" ? undefined : value, id: undefined })
            }
            options={[
              { value: "all", label: t("conversations.filter.allProjects") },
              ...projects.map((p) => ({ value: p.id, label: p.name })),
            ]}
          />
        </div>
        {peopleFilters.map((side) => (
          <div key={side} className="grid gap-1.5">
            <span className="font-medium text-muted-foreground text-xs">
              {t(`conversations.filter.${side}`)}
            </span>
            <Choice
              label={t(`conversations.filter.${side}`)}
              value={people[side] ?? "all"}
              onChange={(value) =>
                updateSearch({ [side]: value === "all" ? undefined : value, id: undefined })
              }
              options={[
                { value: "all", label: t("conversations.filter.allPeople") },
                ...allUsers
                  .filter((u) => side !== "with" || tab === "all" || u.id !== account.id)
                  .map((u) => ({ value: u.id, label: conversationSenderLabel(u) })),
              ]}
            />
          </div>
        ))}
        {hasFilters && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              updateSearch({ ...noFilters, id: undefined });
              setFilterOpen(false);
            }}
          >
            {t("conversations.filter.clear")}
          </Button>
        )}
      </PopoverContent>
    </Popover>
  );

  const phoneIssue =
    selectedItem?.issue ?? (isMessages ? (selectedMessages.data?.pages[0]?.issue ?? null) : null);
  const phoneProjectId =
    selectedItem?.project_id ??
    (isMessages
      ? selectedMessages.data?.pages[0]?.project_id
      : (selectedQuestion.data?.project_id ?? undefined));
  const phoneProject = phoneProjectId ? projectsById.get(phoneProjectId) : undefined;

  return (
    <>
      {mobileDetailOpen ? (
        <TopBar
          title={t("conversations.title")}
          back
          crumbs={[
            {
              id: "conversations-back",
              className: "lg:hidden",
              node: (
                <Link
                  to="/w/$slug/conversations"
                  params={{ slug: workspace.slug }}
                  search={buildSearch({ id: undefined })}
                  aria-label={t("conversations.list.back")}
                >
                  <span className="sr-only">{t("conversations.list.back")}</span>
                </Link>
              ),
            },
          ]}
          actions={
            <>
              {shareButton}
              <div className="lg:hidden">
                <ConversationHeaderActions workspaceSlug={workspace.slug} issue={phoneIssue} />
              </div>
              <div className="max-lg:hidden">{filterButton}</div>
            </>
          }
          beside={
            <div className="min-w-0 truncate lg:hidden">
              <ConversationHeaderTitle
                workspaceSlug={workspace.slug}
                issue={phoneIssue}
                project={phoneProject}
              />
            </div>
          }
        />
      ) : (
        <TopBar
          title={t("conversations.title")}
          actions={
            <>
              {shareButton}
              {filterButton}
            </>
          }
        />
      )}
      <div className="flex min-h-0 flex-1 overflow-hidden">
        <div
          className={cn(
            "flex min-h-0 w-full shrink-0 flex-col border-r lg:w-[23.5rem] xl:w-[25rem]",
            mobileDetailOpen && "max-lg:hidden",
          )}
        >
          <ConversationListPane
            tabs={tabs}
            tab={tab}
            onTabChange={(nextTab) => {
              setKeptId(undefined);
              updateSearch({ tab: nextTab, id: undefined });
            }}
            counts={counts}
            items={items}
            selectedId={selectedId}
            onSelect={(id) => {
              setKeptId(undefined);
              updateSearch({ id });
            }}
            findUser={findUser}
            projectsById={projectsById}
            filtered={hasFilters}
            onClearFilters={() => updateSearch({ ...noFilters, id: undefined })}
            isPending={list.isPending}
            isError={list.isError}
            error={list.error}
            onRetry={() => void list.refetch()}
            hasNextPage={Boolean(list.hasNextPage)}
            isFetchingNextPage={list.isFetchingNextPage}
            onLoadMore={() => void list.fetchNextPage()}
          />
        </div>
        <div
          className={cn(
            "flex min-h-0 min-w-0 flex-1 flex-col",
            !mobileDetailOpen && "max-lg:hidden",
          )}
        >
          {selectedId || keptId ? (
            <ConversationDetailPane
              workspaceId={workspace.id}
              workspaceSlug={workspace.slug}
              tab={tab}
              conversationId={selectedId ?? keptId ?? ""}
              item={selectedItem}
              findUser={findUser}
              allUsers={allUsers}
              projectsById={projectsById}
              onBeforeSettle={handleBeforeSettle}
              onSettled={handleSettled}
            />
          ) : (
            <div className="flex flex-1 items-center justify-center p-(--gutter)">
              {!list.isPending && items.length > 0 && (
                <EmptyState icon={MessagesSquare} title={t("conversations.empty.select")} />
              )}
            </div>
          )}
        </div>
      </div>
    </>
  );
}
