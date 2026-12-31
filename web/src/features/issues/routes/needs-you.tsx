import { useQuery } from "@tanstack/react-query";
import { Link, useSearch } from "@tanstack/react-router";
import { Bot, ExternalLink, Hand, Server, Tag } from "lucide-react";
import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { useAccount } from "@/api/account";
import { api } from "@/api/client";
import { useFindUser } from "@/api/members";
import { useNeedsYou } from "@/api/needs-you";
import { useTagReleaseNow } from "@/api/planning";
import { useProjects } from "@/api/projects";
import type {
  AgentNeed,
  GitNeed,
  Need,
  NeedQuestion,
  NeedReason,
  Question,
  ReleaseNeed,
} from "@/api/types";
import { Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { PriorityIcon } from "@/components/issue-icons";
import { GroupHeader, ScrollArea } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { jobWaitText, programDisplayName } from "@/features/agents/status";
import { waitingText } from "@/features/github-issues/box-line";
import { StopReleaseTagDialog } from "@/features/planning/release-tag-notice";
import { TopBar, useWorkspace } from "@/features/shell";
import { t, translateDetail } from "@/i18n";
import { creditName } from "@/lib/credit";
import { readDraft } from "@/lib/drafts";
import { formatDateTime, formatNumber, formatRelative } from "@/lib/format";
import { personName } from "@/lib/person";
import { cn } from "@/lib/utils";
import { AgentActions } from "../detail/agent-actions";
import { PlanDecision, PlanText } from "../detail/plan";
import {
  Answers,
  ForPersonLine,
  NoteForm,
  QuestionResult,
  QuestionStateLine,
  QuestionTexts,
  useQuestionPerspective,
  useQuestionSeen,
} from "../detail/question";
import { Controls, PanelLink } from "../marks";
import { needRowClass, touchRowClass } from "../measures";
import { openIssue } from "../open-issue";
import { useIssueKeys } from "../selection";
import { NeedsYouSkeleton } from "../skeletons";

/** In the order of the server, which puts what holds up work first. */
const groups: {
  name: "question" | "approval" | "blocked" | "idle" | "status";
  of: NeedReason[];
}[] = [
  { name: "question", of: ["question"] },
  { name: "approval", of: ["plan", "approval"] },
  { name: "blocked", of: ["waiting", "failed"] },
  { name: "idle", of: ["not_started", "quiet"] },
  { name: "status", of: ["status"] },
];

/** Finds the project behind a non-holding question, whether standalone or on someone else's issue. */
function projectOfQuestion<T extends { id: string; key: string }>(
  question: NeedQuestion,
  projects: T[] | undefined,
): T | undefined {
  if (!projects) return undefined;
  if (question.project_id) return projects.find(({ id }) => id === question.project_id);
  if (!question.issue_key) return undefined;
  const dash = question.issue_key.lastIndexOf("-");
  if (dash <= 0) return undefined;
  const key = question.issue_key.slice(0, dash);
  return projects.find((project) => project.key === key);
}

/** What cannot go on without the person. An entry leaves when it is settled, not when it was seen. */
export default function NeedsYouRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const needs = useNeedsYou(workspace.id);
  const { data } = needs;
  const items = data?.items ?? noNeeds;
  const loose = data?.questions ?? noQuestions;
  const boxes = data?.github ?? [];
  const agents = data?.agents ?? [];
  const releases = data?.releases ?? [];
  const follow = useIssueKeys(useMemo(() => items.map(({ issue }) => issue), [items]));
  const [keptIds, setKeptIds] = useState<NeedQuestion[]>([]);
  const seenQuestionsRef = useRef<Map<string, NeedQuestion>>(new Map());
  const sentByMeRef = useRef<Set<string>>(new Set());

  // When a question disappears while the user has an unsent draft (answered elsewhere), keep it visible.
  useEffect(() => {
    if (!data) return;
    const current = new Map<string, NeedQuestion>();
    for (const q of loose) current.set(q.id, q);
    for (const item of items) {
      if (item.question && item.reason === "question") {
        current.set(item.question.id, {
          ...item.question,
          issue_key: item.issue.key,
          issue_title: item.issue.title,
        });
      }
    }
    const vanished: NeedQuestion[] = [];
    for (const [id, prev] of seenQuestionsRef.current) {
      if (current.has(id)) continue;
      const sent = sentByMeRef.current.delete(id);
      const answerDraft = readDraft<string>(`${account.id}.answer.${id}`);
      const noteDraft = readDraft<string>(`${account.id}.note.${id}`);
      // An earlier answer on this page suppresses only the answer draft, not a later unsent note.
      if (noteDraft?.trim() || (!sent && answerDraft?.trim())) vanished.push(prev);
    }
    seenQuestionsRef.current = current;
    if (vanished.length > 0) {
      setKeptIds((prev) => {
        const known = new Set(prev.map((q) => q.id));
        const next = [...prev];
        for (const q of vanished) {
          if (!known.has(q.id)) next.push(q);
        }
        return next;
      });
    }
  }, [account.id, data, items, loose]);

  const keptActive = keptIds.filter(
    (q) =>
      !loose.some((cur) => cur.id === q.id) && !items.some((item) => item.question?.id === q.id),
  );
  const shownCount = items.length + loose.length + agents.length + releases.length;
  const totalCount = data?.total ?? 0;

  return (
    <>
      <TopBar title={t("common.nav.needsYou")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {needs.isPending && <NeedsYouSkeleton />}
        {needs.isError && !data && (
          <ErrorState error={needs.error} onRetry={() => void needs.refetch()} />
        )}
        {data &&
          items.length +
            loose.length +
            keptActive.length +
            boxes.length +
            agents.length +
            releases.length ===
            0 && (
            <EmptyState
              icon={Hand}
              title={t("issues.needs.empty")}
              description={t("issues.needs.emptyDescription")}
            />
          )}
        {groups.map(({ name, of }) => {
          const group = items.filter(({ reason }) => of.includes(reason));
          const extraQuestions = name === "question" ? loose : noQuestions;
          const keptQuestions = name === "question" ? keptActive : noQuestions;
          const count = group.length + extraQuestions.length;
          if (count === 0 && keptQuestions.length === 0) return null;
          // The last group that is shown goes on after the last entry.
          const isCut =
            data &&
            totalCount > shownCount &&
            (group.length > 0 ? group.at(-1) === items.at(-1) : items.length === 0);
          return (
            <section key={name}>
              <GroupHeader
                title={t(`issues.needs.group.${name}`)}
                facts={<span>{`${formatNumber(count)}${isCut ? "+" : ""}`}</span>}
              />
              <ul className="divide-y border-b">
                {group.map((need) => (
                  <NeedRow
                    key={need.issue.id}
                    need={need}
                    onSettle={follow}
                    onQuestionAnswered={(id) => sentByMeRef.current.add(id)}
                  />
                ))}
                {extraQuestions.map((question) => (
                  <NeedQuestionRow
                    key={question.id}
                    question={question}
                    onAnswered={() => sentByMeRef.current.add(question.id)}
                  />
                ))}
                {keptQuestions.map((question) => (
                  <KeptQuestionRow
                    key={`kept:${question.id}`}
                    snapshot={question}
                    onDismiss={() =>
                      setKeptIds((prev) => prev.filter((item) => item.id !== question.id))
                    }
                  />
                ))}
              </ul>
            </section>
          );
        })}
        {data && totalCount > shownCount && (
          <p className="px-(--gutter) py-2 text-muted-foreground text-xs">
            {t("issues.needs.cutOff", { shown: items.length + loose.length, total: totalCount })}
          </p>
        )}
        {releases.length > 0 && (
          <section>
            <GroupHeader
              title={t("issues.needs.group.releases")}
              facts={<span>{formatNumber(releases.length)}</span>}
            />
            <ul className="divide-y border-b">
              {releases.map((item) => (
                <ReleaseNeedRow key={`${item.kind}:${item.release_id}`} item={item} />
              ))}
            </ul>
          </section>
        )}
        {agents.length > 0 && (
          <section>
            <GroupHeader
              title={t("issues.needs.group.agents")}
              facts={<span>{formatNumber(agents.length)}</span>}
            />
            <ul className="divide-y border-b">
              {agents.map((item) => (
                <AgentNeedRow key={`${item.kind}:${item.id}`} item={item} />
              ))}
            </ul>
          </section>
        )}
        {boxes.length > 0 && (
          <section>
            <GroupHeader title={t("git.box.title")} />
            <ul className="divide-y border-b">
              {boxes.map((box) => (
                <BoxRow key={box.project_id} box={box} />
              ))}
            </ul>
          </section>
        )}
      </ScrollArea>
    </>
  );
}

/** Shows a non-holding question (standalone or on someone else's issue) directly in Needs you. */
function NeedQuestionRow({
  question,
  onAnswered,
}: {
  question: NeedQuestion;
  onAnswered: () => void;
}) {
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const projects = useProjects(workspace.id).data;
  const project = projectOfQuestion(question, projects);
  const { issue: openRef } = useSearch({ strict: false });
  const open = Boolean(question.issue_key && openRef === question.issue_key);
  const asker = creditName(findUser(question.asked_by), question.imported_name);
  const lookup = { user: findUser };
  const perspective = useQuestionPerspective(question, workspace.id, true);
  const seenRef = useQuestionSeen(question, perspective.canMarkSeen);
  const headingId = `need-q-${question.id}`;

  const subtitleParts: React.ReactNode[] = [];
  if (question.issue_key) subtitleParts.push(question.issue_key);
  if (project) subtitleParts.push(project.name);
  if (question.issue_key) {
    subtitleParts.push(t("issues.needs.question", { name: asker }));
  } else {
    subtitleParts.push(t("issues.needs.noIssue"));
  }

  return (
    <li
      ref={seenRef}
      data-need-question-id={question.id}
      aria-labelledby={headingId}
      className={cn(
        "relative hover:bg-muted/60 keyboard:has-[a[data-row-link]:focus-visible]:ring-2 keyboard:has-[a[data-row-link]:focus-visible]:ring-ring keyboard:has-[a[data-row-link]:focus-visible]:ring-inset",
        open && "bg-muted",
      )}
    >
      <div className={needRowClass}>
        <Bot aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-1">
          {question.issue_key ? (
            <PanelLink
              issueKey={question.issue_key}
              data-row-link=""
              aria-current={open || undefined}
              className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
            >
              <span id={headingId}>{question.issue_title || question.issue_key}</span>
            </PanelLink>
          ) : (
            <span id={headingId} className="block truncate">
              {t("issues.question.asks", { name: asker })}
            </span>
          )}
          <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-muted-foreground text-xs tabular-nums">
            <span className="min-w-0 truncate">{subtitleParts.join(" · ")}</span>
            <span aria-hidden="true" className="shrink-0">
              ·
            </span>
            <RelativeTime short value={question.created_at} className="shrink-0" />
          </p>
        </div>
      </div>
      <div className="relative z-10 ml-6 grid min-w-0 grid-cols-1 gap-3 px-(--gutter) pt-1 pb-4">
        <div className="min-w-0 font-medium wrap-anywhere">
          <Markdown value={question.body} workspaceId={workspace.id} />
        </div>
        {perspective.isMulti && <ForPersonLine question={question} lookup={lookup} />}
        <QuestionStateLine
          question={question}
          lookup={lookup}
          perspective={perspective}
          workspaceId={workspace.id}
        />
        {question.explanation && (
          <div className="min-w-0 wrap-anywhere">
            <Markdown value={question.explanation} workspaceId={workspace.id} />
          </div>
        )}
        <QuestionTexts texts={question.texts} workspaceId={workspace.id} lookup={lookup} />
        {perspective.canAnswer ? (
          <Answers
            key={question.id}
            question={question}
            mode={perspective.answerMode}
            canAskBack={perspective.canAskBack}
            onSuccess={onAnswered}
          />
        ) : perspective.canAddNote ? (
          <NoteForm key={question.id} questionId={question.id} />
        ) : (
          <>
            {perspective.unaskedWaitAll && (
              <p className="text-muted-foreground text-xs">
                {t(
                  question.issue_id
                    ? "issues.question.waitAllNotAskedIssue"
                    : "issues.question.waitAllNotAsked",
                )}
              </p>
            )}
            {!perspective.waitsForAsker && question.options.length > 0 && (
              <ul className="grid list-disc gap-1 pl-5">
                {question.options.map((option) => (
                  <li key={option} className="wrap-anywhere">
                    {option}
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </div>
    </li>
  );
}

/** Keeps a question visible in Needs you after someone else answered it while the user was typing. */
function KeptQuestionRow({
  snapshot,
  onDismiss,
}: {
  snapshot: NeedQuestion;
  onDismiss: () => void;
}) {
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const projects = useProjects(workspace.id).data;
  const project = projectOfQuestion(snapshot, projects);
  const latest = useQuery({
    queryKey: ["question", snapshot.id],
    queryFn: ({ signal }) => api.get<Question>(`/questions/${snapshot.id}`, undefined, signal),
  });
  const question = latest.data ?? snapshot;
  const asker = creditName(findUser(question.asked_by), question.imported_name);
  const lookup = { user: findUser };
  const perspective = useQuestionPerspective(question, workspace.id, true);

  return (
    <li data-need-kept-question-id={snapshot.id} className="relative">
      <div className={needRowClass}>
        <Bot aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-1">
          {snapshot.issue_key ? (
            <PanelLink issueKey={snapshot.issue_key} className="block truncate outline-none">
              {snapshot.issue_title || snapshot.issue_key}
            </PanelLink>
          ) : (
            <span className="block truncate">{t("issues.question.asks", { name: asker })}</span>
          )}
          <p className="truncate text-muted-foreground text-xs tabular-nums">
            {[snapshot.issue_key, project?.name, !snapshot.issue_key && t("issues.needs.noIssue")]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
        <Controls className={cn("gap-2", touchRowClass)}>
          <Button variant="ghost" size="sm" onClick={onDismiss}>
            {t("issues.needs.questionDismiss")}
          </Button>
        </Controls>
      </div>
      <div className="relative z-10 ml-6 grid min-w-0 grid-cols-1 gap-3 px-(--gutter) pt-1 pb-4">
        <div className="min-w-0 font-medium wrap-anywhere">
          <Markdown value={question.body} workspaceId={workspace.id} />
        </div>
        <QuestionTexts texts={question.texts} workspaceId={workspace.id} lookup={lookup} />
        <QuestionResult
          question={question}
          workspaceId={workspace.id}
          lookup={lookup}
          perspective={perspective}
        />
      </div>
    </li>
  );
}

/** onSettle gives the focus to the next entry once this one is gone. */
function NeedRow({
  need,
  onSettle,
  onQuestionAnswered,
}: {
  need: Need;
  onSettle: (id: string) => void;
  onQuestionAnswered: (questionId: string) => void;
}) {
  const { reason, issue, question, since, talk_agent_id: talkAgentId } = need;
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const project = useProjects(workspace.id).data?.find(({ id }) => id === issue.project_id);
  const { issue: openRef } = useSearch({ strict: false });
  const open = openRef === issue.key || openRef === issue.id;
  const wrapDetail =
    reason === "waiting" &&
    need.next_step === "Review the issue and decide how to continue" &&
    Boolean(need.detail);
  const settle = () => onSettle(issue.id);
  const chatLink =
    talkAgentId && question && project
      ? {
          to: "/w/$slug/p/$projectKey/agents" as const,
          params: { slug: workspace.slug, projectKey: project.key },
          search: { agent: talkAgentId, tab: "talk" as const, question: question.id },
        }
      : null;

  return (
    <li
      data-issue-item=""
      className={cn(
        "relative hover:bg-muted/60 keyboard:has-[a[data-row-link]:focus-visible]:ring-2 keyboard:has-[a[data-row-link]:focus-visible]:ring-ring keyboard:has-[a[data-row-link]:focus-visible]:ring-inset",
        open && "bg-muted",
      )}
    >
      <div className={needRowClass}>
        <PriorityIcon priority={issue.priority} className="size-4 shrink-0" />
        <div className="min-w-0 flex-1">
          {chatLink ? (
            <Link
              {...chatLink}
              data-row-link=""
              data-issue={issue.id}
              className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
            >
              {issue.title}
            </Link>
          ) : (
            <PanelLink
              issueKey={issue.key}
              data-row-link=""
              data-issue={issue.id}
              aria-current={open || undefined}
              // The link covers the whole entry, below the buttons.
              className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
            >
              {issue.title}
            </PanelLink>
          )}
          <p
            className={cn(
              "min-w-0 text-muted-foreground text-xs tabular-nums",
              wrapDetail ? "wrap-anywhere" : "flex",
            )}
          >
            <span className={wrapDetail ? undefined : "shrink-0 whitespace-pre"}>
              {`${issue.key} · `}
            </span>
            <About need={need} wrap={wrapDetail} />
            {reason !== "quiet" && (
              <span className={wrapDetail ? undefined : "shrink-0 whitespace-pre"}>
                {" · "}
                <RelativeTime short value={since} />
              </span>
            )}
          </p>
        </div>
        {!question && (
          <Controls
            className={cn(
              "gap-2",
              // Two buttons leave no room for the title beside them.
              (reason === "quiet" || reason === "not_started") && "@max-xl:basis-full @max-xl:pl-6",
              touchRowClass,
            )}
          >
            {reason === "status" || reason === "waiting" || reason === "failed" ? (
              <Button variant="outline" size="sm" onClick={() => openIssue(issue.key)}>
                {t("issues.needs.open")}
              </Button>
            ) : (
              <AgentActions issueId={issue.id} state={issue.agent_state} onSend={settle} />
            )}
          </Controls>
        )}
      </div>
      {question && (
        // Its text can be selected, so the link lies below it.
        <div className="relative z-10 ml-6 grid min-w-0 grid-cols-1 gap-3 px-(--gutter) pt-1 pb-4">
          {reason === "plan" ? (
            <Fragment key={question.id}>
              <PlanText text={question.body} workspaceId={workspace.id} />
              <PlanDecision plan={question} onSend={settle} />
            </Fragment>
          ) : (
            <NeedIssueQuestion
              key={question.id}
              question={question}
              lookup={{ user: findUser }}
              workspaceId={workspace.id}
              onSend={settle}
              onAnswered={() => onQuestionAnswered(question.id)}
            />
          )}
        </div>
      )}
    </li>
  );
}

function NeedIssueQuestion({
  question,
  lookup,
  workspaceId,
  onSend,
  onAnswered,
}: {
  question: Question;
  lookup: { user: ReturnType<typeof useFindUser> };
  workspaceId: string;
  onSend: () => void;
  onAnswered: () => void;
}) {
  const perspective = useQuestionPerspective(question, workspaceId, true);
  const seenRef = useQuestionSeen(question, perspective.canMarkSeen);
  return (
    <div ref={seenRef} className="grid min-w-0 grid-cols-1 gap-3">
      <div className="min-w-0 font-medium wrap-anywhere">
        <Markdown value={question.body} workspaceId={workspaceId} />
      </div>
      {perspective.isMulti && <ForPersonLine question={question} lookup={lookup} />}
      <QuestionStateLine
        question={question}
        lookup={lookup}
        perspective={perspective}
        workspaceId={workspaceId}
      />
      {question.explanation && (
        <div className="min-w-0 wrap-anywhere">
          <Markdown value={question.explanation} workspaceId={workspaceId} />
        </div>
      )}
      <QuestionTexts texts={question.texts} workspaceId={workspaceId} lookup={lookup} />
      {perspective.canAnswer ? (
        <Answers
          key={question.id}
          question={question}
          mode={perspective.answerMode}
          canAskBack={perspective.canAskBack}
          onSend={onSend}
          onSuccess={onAnswered}
        />
      ) : perspective.canAddNote ? (
        <NoteForm key={question.id} questionId={question.id} />
      ) : (
        <>
          {perspective.unaskedWaitAll && (
            <p className="text-muted-foreground text-xs">
              {t(
                question.issue_id
                  ? "issues.question.waitAllNotAskedIssue"
                  : "issues.question.waitAllNotAsked",
              )}
            </p>
          )}
          {!perspective.waitsForAsker && question.options.length > 0 && (
            <ul className="grid list-disc gap-1 pl-5">
              {question.options.map((option) => (
                <li key={option} className="wrap-anywhere">
                  {option}
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}

function agentNeedText(item: AgentNeed): { title: string; subtitle: string } {
  const runner = item.runner_name || t("agents.settings.runner");
  switch (item.kind) {
    case "signed_out":
      return {
        title: t("issues.needs.agent.signed_out", {
          program: programDisplayName(item.program),
          runner,
        }),
        subtitle: t("issues.needs.agent.signed_out_sub"),
      };
    case "runner_away":
      return {
        title: t("issues.needs.agent.runner_away", { runner }),
        subtitle: t("issues.needs.agent.runner_away_sub"),
      };
    case "disk_low":
      return {
        title: t("issues.needs.agent.disk_low", { runner }),
        subtitle: t("issues.needs.agent.disk_low_sub"),
      };
    case "unpushed": {
      const commits =
        item.commits && item.commits > 0
          ? t("issues.needs.agent.unpushed_commits", { count: item.commits })
          : t("issues.needs.agent.unpushed_sub");
      return {
        title: t("issues.needs.agent.unpushed", { key: item.issue_key || "—", runner }),
        subtitle: item.title ? `${item.title} · ${commits}` : commits,
      };
    }
    case "proposal":
      return {
        title: item.title
          ? t("issues.needs.agent.proposal", { title: item.title })
          : t("issues.needs.agent.proposal_fallback"),
        subtitle: item.program
          ? `${programDisplayName(item.program)} · ${t("issues.needs.agent.proposal_sub")}`
          : t("issues.needs.agent.proposal_sub"),
      };
    case "brain_change":
      return {
        title: t("issues.needs.agent.brain_change"),
        subtitle: item.title || t("issues.needs.agent.brain_change_sub"),
      };
    case "team_idle":
      return {
        title: item.title
          ? t("issues.needs.agent.team_idle", { project: item.title })
          : t("issues.needs.agent.team_idle_fallback"),
        subtitle: item.reason || t("issues.needs.agent.team_idle_sub"),
      };
  }
}

/** Release tag announcements, workflow blocks, and repeated tag-run failures. */
function ReleaseNeedRow({ item }: { item: ReleaseNeed }) {
  const workspace = useWorkspace();
  const project = useProjects(workspace.id).data?.find(({ id }) => id === item.project_id);
  const [stopping, setStopping] = useState(false);
  const tagNow = useTagReleaseNow(workspace.id, item.project_id);
  const sha = item.commit_sha.length > 7 ? item.commit_sha.slice(0, 7) : item.commit_sha;

  const title =
    item.kind === "announced"
      ? t("issues.needs.release.announced", { tag: item.tag_name })
      : item.kind === "workflow_blocked"
        ? t("issues.needs.release.workflow_blocked", { tag: item.tag_name })
        : item.kind === "stalled"
          ? t("issues.needs.release.stalled", { name: item.release_name })
          : t("issues.needs.release.tag_failed", { tag: item.tag_name });
  const parts = [project?.name, item.repo_name, sha];
  if (item.kind === "announced" && item.tag_at) {
    parts.push(formatDateTime(item.tag_at));
  } else if (item.kind === "workflow_blocked") {
    parts.push(t("issues.needs.release.workflow_blocked_sub"));
  } else if (item.kind === "stalled" && item.detail) {
    parts.push(translateDetail(item.detail) ?? item.detail);
  } else if (item.kind === "tag_failed" && item.failed_jobs?.length) {
    parts.push(item.failed_jobs.join(", "));
  }
  const subtitle = parts.filter(Boolean).join(" · ");

  const releaseLink = project
    ? {
        to: "/w/$slug/p/$projectKey/releases/$releaseId" as const,
        params: {
          slug: workspace.slug,
          projectKey: project.key,
          releaseId: item.release_id,
        },
      }
    : null;

  return (
    <li className="relative hover:bg-muted/60 keyboard:has-[a[data-row-link]:focus-visible]:ring-2 keyboard:has-[a[data-row-link]:focus-visible]:ring-ring keyboard:has-[a[data-row-link]:focus-visible]:ring-inset">
      <div className={needRowClass}>
        <Tag aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-1">
          {releaseLink ? (
            <Link
              {...releaseLink}
              data-row-link=""
              className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
            >
              {title}
            </Link>
          ) : (
            <span className="block truncate">{title}</span>
          )}
          <p className="flex min-w-0 text-muted-foreground text-xs tabular-nums">
            <span className="truncate">{subtitle}</span>
            <span className="shrink-0 whitespace-pre">
              {" · "}
              <RelativeTime short value={item.tag_at || item.since} />
            </span>
          </p>
          {tagNow.error && <FormError error={tagNow.error} />}
        </div>
        <Controls
          className={cn(
            "gap-2",
            item.kind === "announced" && "@max-xl:basis-full @max-xl:pl-6",
            touchRowClass,
          )}
        >
          {item.kind === "announced" ? (
            <>
              <Button variant="outline" size="sm" onClick={() => setStopping(true)}>
                {t("planning.release.tag.stop")}
              </Button>
              {item.can_tag_now && (
                <Button
                  variant="outline"
                  size="sm"
                  pending={tagNow.isPending}
                  onClick={() => tagNow.mutate(item.release_id)}
                >
                  {t("planning.release.tag.now")}
                </Button>
              )}
            </>
          ) : (
            <>
              {item.run_url && (
                <Button asChild variant="outline" size="sm">
                  <a href={item.run_url} target="_blank" rel="noreferrer">
                    <ExternalLink aria-hidden="true" className="size-3.5" />
                    {t("issues.needs.release.openRun")}
                  </a>
                </Button>
              )}
              {releaseLink && (
                <Button asChild variant="outline" size="sm">
                  <Link {...releaseLink}>{t("issues.needs.open")}</Link>
                </Button>
              )}
            </>
          )}
        </Controls>
      </div>
      {stopping && (
        <StopReleaseTagDialog
          workspaceId={workspace.id}
          projectId={item.project_id}
          releaseId={item.release_id}
          tagName={item.tag_name}
          commitSHA={item.commit_sha}
          onClose={() => setStopping(false)}
        />
      )}
    </li>
  );
}

/** Runner, program, proposal, and brain items that cannot proceed without a person. */
function AgentNeedRow({ item }: { item: AgentNeed }) {
  const workspace = useWorkspace();
  const project = useProjects(workspace.id).data?.find(({ id }) => id === item.project_id);
  const isRunner =
    item.kind === "signed_out" ||
    item.kind === "runner_away" ||
    item.kind === "disk_low" ||
    item.kind === "unpushed";
  const Icon = isRunner ? Server : Bot;
  const { title, subtitle } = agentNeedText(item);
  const openTo =
    isRunner || !project
      ? { to: "/settings/runners" as const }
      : {
          to: "/w/$slug/p/$projectKey/agents" as const,
          params: { slug: workspace.slug, projectKey: project.key },
          search:
            item.kind === "brain_change"
              ? ({ agent: item.agent_id, tab: "brain", view: "list" } as const)
              : ({ view: "list" } as const),
        };

  return (
    <li className="relative hover:bg-muted/60 keyboard:has-[a[data-row-link]:focus-visible]:ring-2 keyboard:has-[a[data-row-link]:focus-visible]:ring-ring keyboard:has-[a[data-row-link]:focus-visible]:ring-inset">
      <div className={needRowClass}>
        <Icon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-1">
          <Link
            {...openTo}
            data-row-link=""
            className="block truncate outline-none after:absolute after:inset-0 focus-visible:ring-0"
          >
            {title}
          </Link>
          <p className="flex min-w-0 text-muted-foreground text-xs tabular-nums">
            <span className="truncate">{subtitle}</span>
            <span className="shrink-0 whitespace-pre">
              {" · "}
              <RelativeTime short value={item.since} />
            </span>
          </p>
        </div>
        <Controls className={cn("gap-2", touchRowClass)}>
          <Button asChild variant="outline" size="sm">
            <Link {...openTo}>{t("issues.needs.open")}</Link>
          </Button>
        </Controls>
      </div>
    </li>
  );
}

/** What strangers wrote at GitHub. It is decided in the box of the project. */
function BoxRow({ box: { project_id, issues, later } }: { box: GitNeed }) {
  const workspace = useWorkspace();
  const project = useProjects(workspace.id).data?.find(({ id }) => id === project_id);
  if (!project) return null;
  return (
    <li>
      <Link
        to="/w/$slug/p/$projectKey/from-github"
        params={{ slug: workspace.slug, projectKey: project.key }}
        search={{ show: issues === 0 ? "later" : undefined }}
        className={cn(
          needRowClass,
          "outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted",
        )}
      >
        <ProjectIcon project={project} className="size-4 shrink-0" />
        <span className="min-w-0 flex-1">
          <span className="block truncate">{project.name}</span>
          <span className="block truncate text-muted-foreground text-xs tabular-nums">
            {waitingText(issues, later)}
          </span>
        </span>
      </Link>
    </li>
  );
}

/** Who it is about: the agent, or for a status its name and who has the issue. */
function About({
  need: { reason, issue, question, wait_cause: waitCause, detail, next_step: nextStep },
  wrap = false,
}: {
  need: Need;
  wrap?: boolean;
}) {
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const project = useProjects(workspace.id).data?.find(({ id }) => id === issue.project_id);
  const assignee = findUser(issue.assignee_id);
  const name = assignee ? personName(assignee) : t("common.agent");
  const text = () => {
    switch (reason) {
      case "question":
      case "plan":
        return t(`issues.needs.${reason}`, {
          name: creditName(findUser(question?.asked_by), question?.imported_name ?? null),
        });
      case "waiting":
      case "failed": {
        if (waitCause) {
          const localized = jobWaitText({ wait_cause: waitCause, detail: detail ?? "" });
          if (localized) return localized;
        }
        const localizedNext =
          nextStep === "Retry"
            ? t("issues.needs.next.retry")
            : nextStep === "Look at the pull request"
              ? t("issues.needs.next.lookAtPR")
              : nextStep === "Review the issue and decide how to continue"
                ? t("issues.needs.next.reviewLimit")
                : nextStep;
        return [
          detail ? (translateDetail(detail) ?? detail) : t(`issues.needs.${reason}`, { name }),
          localizedNext,
        ]
          .filter(Boolean)
          .join(" · ");
      }
      case "quiet":
        return t("issues.needs.quiet", {
          name,
          when: formatRelative(issue.agent_seen_at ?? issue.updated_at),
        });
      case "status": {
        const status = project?.statuses.find(({ id }) => id === issue.status_id);
        return [status?.name, assignee && personName(assignee)].filter(Boolean).join(" · ");
      }
      default:
        return t(`issues.needs.${reason}`, { name });
    }
  };
  return <span className={wrap ? undefined : "truncate"}>{text()}</span>;
}

const noNeeds: Need[] = [];
const noQuestions: NeedQuestion[] = [];
