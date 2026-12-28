import { Link } from "@tanstack/react-router";
import { Copy, ExternalLink, MessagesSquare } from "lucide-react";
import { useMemo } from "react";
import { toast } from "sonner";
import { useAccount } from "@/api/account";
import { useConversationMessages, useQuestionDetail } from "@/api/conversations";
import { canWriteProject } from "@/api/projects";
import type {
  Comment,
  Conversation,
  ConversationIssue,
  ConversationTab,
  MemberUser,
  Project,
  Question,
  QuestionDelivery,
  QuestionText,
} from "@/api/types";
import { Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { useMinute } from "@/components/relative-time";
import { RowMenu } from "@/components/row-menu";
import { Line, Loading } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { UserAvatar } from "@/components/user-avatar";
import { PlanDecision, PlanText } from "@/features/issues/detail/plan";
import {
  Answers,
  ForPersonLine,
  KeptDraftNotice,
  NoteForm,
  QuestionResult,
  QuestionStateLine,
  splitTexts,
  useQuestionPerspective,
  useQuestionSeen,
} from "@/features/issues/detail/question";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatClockTime, formatDateTime, formatRelative } from "@/lib/format";
import { personName } from "@/lib/person";
import { copyShortLink } from "@/lib/short-link";
import { cn } from "@/lib/utils";
import { conversationSenderLabel } from "./conversation-list";

interface ConversationDetailProps {
  workspaceId: string;
  workspaceSlug: string;
  tab: ConversationTab;
  conversationId: string;
  item: Conversation | undefined;
  findUser: (id: string | null | undefined) => MemberUser | undefined;
  allUsers: MemberUser[];
  projectsById: Map<string, Project>;
  onSettled: (id: string) => void;
  onBeforeSettle: (id: string) => void;
}

export function ConversationHeaderActions({
  workspaceSlug,
  issue,
}: {
  workspaceSlug: string;
  issue: ConversationIssue | null;
}) {
  const copyLink = () => {
    void copyShortLink(window.location.pathname + window.location.search).then((copied) => {
      if (copied) toast.success(t("common.copied"));
      else toast.error(t("common.copyFailed"));
    });
  };
  return (
    <RowMenu label={t("conversations.actions.more")}>
      {issue && (
        <DropdownMenuItem asChild>
          <Link to="/w/$slug/issue/$key" params={{ slug: workspaceSlug, key: issue.key }}>
            <ExternalLink aria-hidden="true" />
            {t("conversations.actions.openIssue")}
          </Link>
        </DropdownMenuItem>
      )}
      <DropdownMenuItem onSelect={() => void copyLink()}>
        <Copy aria-hidden="true" />
        {t("conversations.actions.copyLink")}
      </DropdownMenuItem>
    </RowMenu>
  );
}

export function ConversationHeaderTitle({
  workspaceSlug,
  issue,
  project,
}: {
  workspaceSlug: string;
  issue: ConversationIssue | null;
  project: Project | undefined;
}) {
  if (issue) {
    return (
      <Link
        to="/w/$slug/issue/$key"
        params={{ slug: workspaceSlug, key: issue.key }}
        className="flex min-w-0 items-baseline gap-2 rounded-sm outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span className="shrink-0 text-muted-foreground text-sm tabular-nums">{issue.key}</span>
        <span className="min-w-0 truncate font-medium text-foreground text-sm">{issue.title}</span>
      </Link>
    );
  }
  if (project) {
    return (
      <span className="flex min-w-0 items-center gap-2 text-sm">
        <ProjectIcon project={project} className="size-4 shrink-0" />
        <span className="min-w-0 truncate font-medium text-foreground">{project.name}</span>
      </span>
    );
  }
  return <span className="truncate font-medium text-sm">{t("conversations.title")}</span>;
}

export function ConversationDetailPane({
  workspaceId,
  workspaceSlug,
  tab,
  conversationId,
  item,
  findUser,
  allUsers,
  projectsById,
  onSettled,
  onBeforeSettle,
}: ConversationDetailProps) {
  const isMessages = conversationId.startsWith("m:");
  const messagesQuery = useConversationMessages(isMessages ? conversationId : undefined);
  const questionQuery = useQuestionDetail(!isMessages ? conversationId : undefined);

  const resolvedIssue =
    item?.issue ?? (isMessages ? (messagesQuery.data?.pages[0]?.issue ?? null) : null);
  const resolvedProjectId =
    item?.project_id ??
    (isMessages
      ? messagesQuery.data?.pages[0]?.project_id
      : (questionQuery.data?.project_id ?? undefined));
  const project = resolvedProjectId ? projectsById.get(resolvedProjectId) : undefined;
  const question = item?.question ?? (!isMessages ? questionQuery.data : undefined);

  const ownerOf = useMemo(() => {
    const byId = new Map(allUsers.map((user) => [user.id, user]));
    return (id: string | null | undefined): string | null => {
      if (!id) return null;
      const user = byId.get(id);
      if (!user) return null;
      if (user.kind === "human") return user.id;
      if (user.owner_id) return user.owner_id;
      return user.program_of ? (byId.get(user.program_of)?.owner_id ?? null) : null;
    };
  }, [allUsers]);

  const loading = isMessages
    ? messagesQuery.isPending && !item
    : questionQuery.isPending && !question;
  const loadError = isMessages
    ? messagesQuery.isError && !messagesQuery.data
    : questionQuery.isError && !question;

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <div
        data-edges=""
        className="flex h-11 shrink-0 items-center gap-2 border-b px-(--gutter) max-lg:hidden"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <ConversationHeaderTitle
            workspaceSlug={workspaceSlug}
            issue={resolvedIssue}
            project={project}
          />
        </div>
        <ConversationHeaderActions workspaceSlug={workspaceSlug} issue={resolvedIssue} />
      </div>
      <ScrollArea tabIndex={-1}>
        <div className="mx-auto flex w-full max-w-[44rem] min-w-0 flex-col gap-5 px-(--gutter) py-6 md:py-8">
          {loading && (
            <Loading className="grid gap-4">
              <div className="flex items-center gap-2.5">
                <Skeleton className="size-6 rounded-full" />
                <Line width="36%" />
              </div>
              <Line width="80%" />
              <Line width="64%" />
              <Skeleton className="h-16 w-full rounded-xl" />
              <Skeleton className="h-10 w-full rounded-lg" />
              <Skeleton className="h-10 w-full rounded-lg" />
            </Loading>
          )}
          {loadError && (
            <ErrorState
              error={isMessages ? messagesQuery.error : questionQuery.error}
              onRetry={() => void (isMessages ? messagesQuery.refetch() : questionQuery.refetch())}
            />
          )}
          {!loading && !loadError && isMessages && messagesQuery.data && (
            <AgentMessagesView
              workspaceId={workspaceId}
              pages={messagesQuery.data.pages.map((p) => p.items)}
              findUser={findUser}
              ownerOf={ownerOf}
              isWaiting={Boolean(item?.waits_since)}
              hasEarlier={Boolean(messagesQuery.hasNextPage)}
              loadingEarlier={messagesQuery.isFetchingNextPage}
              onLoadEarlier={() => void messagesQuery.fetchNextPage()}
            />
          )}
          {!loading && !loadError && !isMessages && question && (
            <QuestionConversationView
              question={question}
              tab={tab}
              workspaceId={workspaceId}
              project={project}
              findUser={findUser}
              ownerOf={ownerOf}
              onBeforeSettle={() => onBeforeSettle(question.id)}
              onSettled={() => onSettled(question.id)}
            />
          )}
          {!loading && !loadError && !isMessages && !question && (
            <EmptyState icon={MessagesSquare} title={t("conversations.empty.select")} />
          )}
        </div>
      </ScrollArea>
    </div>
  );
}

function QuestionConversationView({
  question,
  tab,
  workspaceId,
  project,
  findUser,
  ownerOf,
  onBeforeSettle,
  onSettled,
}: {
  question: Question;
  tab: ConversationTab;
  workspaceId: string;
  project: Project | undefined;
  findUser: (id: string | null | undefined) => MemberUser | undefined;
  ownerOf: (id: string | null | undefined) => string | null;
  onBeforeSettle: () => void;
  onSettled: () => void;
}) {
  const account = useAccount();
  const writable = project ? canWriteProject(project) : true;
  const lookup = { workspaceId, user: findUser };
  const perspective = useQuestionPerspective(question, workspaceId, writable);
  const seenRef = useQuestionSeen(question, perspective.canMarkSeen);
  const asker = findUser(question.asked_by);
  const askerName = asker ? asker.name : creditName(undefined, question.imported_name);
  const askerOwnerName = asker?.kind === "agent" ? asker.owner_name : null;
  const [before, after] = splitTexts(question);
  const showsReceiver = tab === "others" || tab === "all";
  const to = question.to_user_id;
  const askedForMe = ownerOf(question.asked_by) === account.id && Boolean(to) && to !== account.id;
  const askedMe = to ? to === account.id : ownerOf(question.answered_by) === account.id;
  const canAdd =
    writable &&
    question.state !== "withdrawn" &&
    (question.state === "open" ? !perspective.canAnswer : true) &&
    (askedForMe || askedMe);

  return (
    <article ref={seenRef} className="grid min-w-0 grid-cols-1 gap-5">
      <div className="flex min-w-0 items-center gap-2.5 text-sm">
        <UserAvatar user={asker} size="md" decorative />
        <p className="min-w-0 truncate">
          <span className="font-semibold text-foreground">{askerName}</span>
          {askerOwnerName && (
            <span className="text-muted-foreground">{` · ${askerOwnerName}`}</span>
          )}
        </p>
        <time
          dateTime={new Date(question.created_at).toISOString()}
          title={formatDateTime(question.created_at)}
          className="shrink-0 text-muted-foreground text-xs tabular-nums"
        >
          {formatClockTime(question.created_at)}
        </time>
      </div>

      {question.kind === "plan" ? (
        <div className="grid min-w-0 grid-cols-1 gap-4">
          <h2 className="font-semibold text-xl leading-snug tracking-tight">
            {t("conversations.question.planLabel")}
          </h2>
          {question.state === "open" && showsReceiver && (
            <div className="grid gap-1">
              <ForPersonLine question={question} lookup={lookup} />
              <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
            </div>
          )}
          <div className="min-w-0 wrap-anywhere">
            <PlanText key={`plan.${question.id}`} text={question.body} workspaceId={workspaceId} />
          </div>
          {question.state === "open" ? (
            <div className="grid min-w-0 gap-2">
              {writable ? (
                <PlanDecision
                  key={question.id}
                  plan={question}
                  onSend={onBeforeSettle}
                  onSuccess={onSettled}
                />
              ) : (
                <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
              )}
              <QuestionDeliveryLine question={question} />
            </div>
          ) : (
            <div className="grid min-w-0 gap-3 border-t pt-4">
              <p className="text-muted-foreground text-xs">
                {question.state === "answered"
                  ? t(question.approved ? "issues.plan.approvedBy" : "issues.plan.sentBackBy", {
                      name: creditName(findUser(question.answered_by), question.answered_name),
                    })
                  : t("conversations.state.closed")}
              </p>
              {question.answer && (
                <div className="min-w-0 text-sm wrap-anywhere">
                  <Markdown value={question.answer} workspaceId={workspaceId} />
                </div>
              )}
              <KeptDraftNotice questionId={question.id} />
            </div>
          )}
        </div>
      ) : (
        <div className="grid min-w-0 grid-cols-1 gap-5">
          <div className="grid min-w-0 gap-2">
            <div className="min-w-0 font-semibold text-xl leading-snug tracking-tight text-foreground wrap-anywhere [&_p]:m-0 [&_p]:font-semibold [&_p]:text-xl [&_p]:leading-snug">
              <Markdown value={question.body} workspaceId={workspaceId} />
            </div>
            {question.explanation && (
              <div className="min-w-0 text-muted-foreground text-sm leading-relaxed wrap-anywhere [&_p:last-child]:mb-0">
                <Markdown value={question.explanation} workspaceId={workspaceId} />
              </div>
            )}
            {question.state === "open" && showsReceiver && (
              <div className="grid gap-1">
                <ForPersonLine question={question} lookup={lookup} />
                <QuestionStateLine question={question} lookup={lookup} perspective={perspective} />
              </div>
            )}
          </div>

          <Thread
            texts={before}
            workspaceId={workspaceId}
            findUser={findUser}
            ownerOf={ownerOf}
            named={tab === "all"}
          />

          {question.state === "open" ? (
            <div className="grid min-w-0 gap-3">
              {perspective.canAnswer ? (
                <Answers
                  key={question.id}
                  question={question}
                  mode={perspective.answerMode}
                  canAskBack={perspective.canAskBack && !askedForMe}
                  canNote={askedForMe && !perspective.waitsForAsker}
                  layout="conversation"
                  placeholder={
                    question.options.length > 0
                      ? t("conversations.question.ownPlaceholder")
                      : undefined
                  }
                  onSend={onBeforeSettle}
                  onSuccess={onSettled}
                />
              ) : (
                <>
                  {!showsReceiver && (
                    <QuestionStateLine
                      question={question}
                      lookup={lookup}
                      perspective={perspective}
                    />
                  )}
                  {!perspective.waitsForAsker && question.options.length > 0 && (
                    <ul className="grid min-w-0 gap-2">
                      {question.options.map((option, index) => (
                        <li
                          key={option}
                          className="flex min-w-0 items-center gap-3 rounded-lg border px-3 py-2 text-muted-foreground text-sm wrap-anywhere"
                        >
                          {index < 4 && (
                            <span
                              aria-hidden="true"
                              className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm bg-muted font-medium text-xs tabular-nums"
                            >
                              {index + 1}
                            </span>
                          )}
                          <span className="min-w-0 flex-1">{option}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </>
              )}
              <QuestionDeliveryLine question={question} />
            </div>
          ) : (
            <QuestionResult
              question={question}
              workspaceId={workspaceId}
              lookup={lookup}
              perspective={perspective}
              answerLayout="conversation"
            />
          )}

          <Thread
            texts={after}
            workspaceId={workspaceId}
            findUser={findUser}
            ownerOf={ownerOf}
            named={tab === "all"}
          />
          {canAdd && <NoteForm key={question.id} questionId={question.id} />}
        </div>
      )}
      {!question.issue_id && (
        <p className="text-muted-foreground text-xs">{t("conversations.question.readers")}</p>
      )}
    </article>
  );
}

/** Formats a delivery notice with its reason and next step in the active language. */
export function questionDeliveryText(delivery: QuestionDelivery, now = Date.now()): string {
  if (delivery.state === "unopened") {
    const tries = delivery.tries ?? 0;
    return tries === 1
      ? t("conversations.question.deliveryUnopenedOne")
      : t("conversations.question.deliveryUnopened", { tries });
  }
  const when =
    delivery.last_used_at !== undefined
      ? now - delivery.last_used_at < 60_000
        ? t("conversations.question.deliveryJustNow")
        : formatRelative(delivery.last_used_at, now)
      : undefined;
  if (delivery.reason === "no_connection") {
    return t("conversations.question.deliveryNoConnection");
  }
  if (delivery.reason === "no_hook") {
    if (delivery.program) {
      if (when) {
        return delivery.hook_supported
          ? t("conversations.question.deliveryNoHookWithHook", {
              program: delivery.program,
              when,
            })
          : t("conversations.question.deliveryNoHookNoSupport", {
              program: delivery.program,
              when,
            });
      }
      return delivery.hook_supported
        ? t("conversations.question.deliveryNoHookUnusedWithHook", { program: delivery.program })
        : t("conversations.question.deliveryNoHookUnusedNoSupport", { program: delivery.program });
    }
    return when
      ? t("conversations.question.deliveryNoHookUnnamedActive", { when })
      : t("conversations.question.deliveryNoHookUnnamed");
  }
  if (delivery.reason === "asleep") {
    if (delivery.program) {
      return when
        ? t("conversations.question.deliveryAsleepActive", { program: delivery.program, when })
        : t("conversations.question.deliveryAsleepUnused", { program: delivery.program });
    }
    return when
      ? t("conversations.question.deliveryAsleepUnnamedActive", { when })
      : t("conversations.question.deliveryAsleepUnnamed");
  }
  return t("conversations.question.deliveryNoSession");
}

/** Quiet delivery notice shown when no session is open or all wake tries went unopened. */
export function QuestionDeliveryLine({ question }: { question: Question }) {
  useMinute();
  if (question.state !== "open" || !question.delivery) return null;
  return (
    <p
      data-question-delivery={question.delivery.state}
      data-question-delivery-reason={question.delivery.reason}
      title={
        question.delivery.last_used_at !== undefined
          ? formatDateTime(question.delivery.last_used_at)
          : undefined
      }
      className="min-w-0 text-muted-foreground text-xs wrap-anywhere"
    >
      {questionDeliveryText(question.delivery)}
    </p>
  );
}

/** The texts below a question, own ones on the right. */
function Thread({
  texts,
  workspaceId,
  findUser,
  ownerOf,
  named,
}: {
  texts: readonly QuestionText[];
  workspaceId: string;
  findUser: (id: string | null | undefined) => MemberUser | undefined;
  ownerOf: (id: string | null | undefined) => string | null;
  /** Names the others, where both sides can be somebody else. */
  named: boolean;
}) {
  const account = useAccount();
  if (texts.length === 0) return null;
  return (
    <ol aria-label={t("issues.question.textsLabel")} className="grid min-w-0 gap-3">
      {texts.map((entry) => {
        const author = findUser(entry.author_id);
        const own = ownerOf(entry.author_id) === account.id;
        const time = formatClockTime(entry.created_at);
        const meta = own
          ? author?.kind === "agent"
            ? `${t("conversations.question.yourAgent")}, ${time}`
            : time
          : named
            ? `${conversationSenderLabel(author)}, ${time}`
            : time;
        return (
          <li
            key={entry.id}
            className={cn("flex min-w-0 items-end gap-2.5", own ? "justify-end" : "justify-start")}
          >
            {!own && <UserAvatar user={author} size="md" decorative />}
            <div
              className={cn(
                "grid min-w-0 max-w-[85%] gap-1.5 rounded-2xl px-4 py-2.5 text-sm wrap-anywhere sm:max-w-[78%]",
                own ? "border bg-background" : "bg-muted",
              )}
            >
              <div className="min-w-0 overflow-x-auto [&_p:last-child]:mb-0">
                <Markdown value={entry.body} workspaceId={workspaceId} />
              </div>
              <time
                dateTime={new Date(entry.created_at).toISOString()}
                title={formatDateTime(entry.created_at)}
                className="text-muted-foreground text-xs tabular-nums"
              >
                {meta}
              </time>
            </div>
            {own && <UserAvatar user={author} size="md" decorative />}
          </li>
        );
      })}
    </ol>
  );
}

function AgentMessagesView({
  workspaceId,
  pages,
  findUser,
  ownerOf,
  isWaiting,
  hasEarlier,
  loadingEarlier,
  onLoadEarlier,
}: {
  workspaceId: string;
  pages: Comment[][];
  findUser: (id: string | null | undefined) => MemberUser | undefined;
  ownerOf: (id: string | null | undefined) => string | null;
  isWaiting: boolean;
  hasEarlier: boolean;
  loadingEarlier: boolean;
  onLoadEarlier: () => void;
}) {
  const account = useAccount();
  // Pages are fetched newest-page-first, each oldest-first internally, so reverse page order.
  const ordered = [...pages].reverse().flat();

  return (
    <div className="grid min-w-0 grid-cols-1 gap-4">
      {hasEarlier && (
        <div className="flex justify-center">
          <Button variant="outline" size="sm" pending={loadingEarlier} onClick={onLoadEarlier}>
            {t("conversations.messages.earlier")}
          </Button>
        </div>
      )}
      <ol aria-label={t("conversations.messages.label")} className="grid min-w-0 gap-3">
        {ordered.map((msg) => {
          const author = findUser(msg.author_id);
          const own = ownerOf(msg.author_id) === account.id;
          const label = author
            ? conversationSenderLabel(author, msg.imported_name)
            : t("common.unknownUser");
          return (
            <li
              key={msg.id}
              className={cn(
                "flex min-w-0 items-end gap-2.5",
                own ? "justify-end" : "justify-start",
              )}
            >
              {!own && <UserAvatar user={author} size="md" decorative />}
              <div
                className={cn(
                  "grid min-w-0 max-w-[85%] gap-1.5 rounded-2xl px-4 py-2.5 text-sm wrap-anywhere sm:max-w-[78%]",
                  own ? "border bg-background" : "bg-muted [&_code]:bg-foreground/10",
                )}
              >
                <div className="min-w-0 overflow-x-auto [&_p:last-child]:mb-0">
                  <Markdown value={msg.body} workspaceId={workspaceId} />
                </div>
                <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-muted-foreground text-xs">
                  <span className="min-w-0 truncate">
                    {own && author ? personName(author) : label}
                  </span>
                  <span aria-hidden="true">·</span>
                  <time
                    dateTime={new Date(msg.created_at).toISOString()}
                    title={formatDateTime(msg.created_at)}
                    className="shrink-0 tabular-nums"
                  >
                    {formatClockTime(msg.created_at)}
                  </time>
                  {isWaiting && msg.message_waits && msg === ordered.at(-1) && (
                    <>
                      <span aria-hidden="true">·</span>
                      <span className="shrink-0">{t("conversations.state.waiting")}</span>
                    </>
                  )}
                </p>
              </div>
              {own && <UserAvatar user={author} size="md" decorative />}
            </li>
          );
        })}
      </ol>
    </div>
  );
}
