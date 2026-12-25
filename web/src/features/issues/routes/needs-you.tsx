import { Link, useSearch } from "@tanstack/react-router";
import { Bot, Hand, Server } from "lucide-react";
import { Fragment, useMemo } from "react";
import { useFindUser } from "@/api/members";
import { useNeedsYou } from "@/api/needs-you";
import { useProjects } from "@/api/projects";
import type { AgentNeed, GitNeed, Need, NeedReason } from "@/api/types";
import { Markdown } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { PriorityIcon } from "@/components/issue-icons";
import { GroupHeader, ScrollArea } from "@/components/layout";
import { ProjectIcon } from "@/components/project-icon";
import { RelativeTime } from "@/components/relative-time";
import { Button } from "@/components/ui/button";
import { waitingText } from "@/features/github-issues/box-line";
import { TopBar, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { creditName } from "@/lib/credit";
import { formatNumber, formatRelative } from "@/lib/format";
import { cn } from "@/lib/utils";
import { AgentActions } from "../detail/agent-actions";
import { PlanDecision, PlanText } from "../detail/plan";
import { Answers } from "../detail/question";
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

/** What cannot go on without the person. An entry leaves when it is settled, not when it was seen. */
export default function NeedsYouRoute() {
  const workspace = useWorkspace();
  const needs = useNeedsYou(workspace.id);
  const { data } = needs;
  const items = data?.items ?? noNeeds;
  const boxes = data?.github ?? [];
  const agents = data?.agents ?? [];
  const follow = useIssueKeys(useMemo(() => items.map(({ issue }) => issue), [items]));

  return (
    <>
      <TopBar title={t("common.nav.needsYou")} />
      <ScrollArea tabIndex={-1} className="pb-(--gutter)">
        {needs.isPending && <NeedsYouSkeleton />}
        {needs.isError && !data && (
          <ErrorState error={needs.error} onRetry={() => void needs.refetch()} />
        )}
        {data && items.length + boxes.length + agents.length === 0 && (
          <EmptyState
            icon={Hand}
            title={t("issues.needs.empty")}
            description={t("issues.needs.emptyDescription")}
          />
        )}
        {groups.map(({ name, of }) => {
          const group = items.filter(({ reason }) => of.includes(reason));
          if (group.length === 0) return null;
          // The last group that is shown goes on after the last entry.
          const isCut = data && data.total > items.length && group.at(-1) === items.at(-1);
          return (
            <section key={name}>
              <GroupHeader
                title={t(`issues.needs.group.${name}`)}
                facts={<span>{`${formatNumber(group.length)}${isCut ? "+" : ""}`}</span>}
              />
              <ul className="divide-y border-b">
                {group.map((need) => (
                  <NeedRow key={need.issue.id} need={need} onSettle={follow} />
                ))}
              </ul>
            </section>
          );
        })}
        {data && data.total > items.length && (
          <p className="px-(--gutter) py-2 text-muted-foreground text-xs">
            {t("issues.needs.cutOff", { shown: items.length, total: data.total })}
          </p>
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

/** onSettle gives the focus to the next entry once this one is gone. */
function NeedRow({ need, onSettle }: { need: Need; onSettle: (id: string) => void }) {
  const { reason, issue, question, since } = need;
  const workspace = useWorkspace();
  const { issue: openRef } = useSearch({ strict: false });
  const open = openRef === issue.key || openRef === issue.id;
  const settle = () => onSettle(issue.id);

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
          <p className="flex min-w-0 text-muted-foreground text-xs tabular-nums">
            <span className="shrink-0 whitespace-pre">{`${issue.key} · `}</span>
            <About need={need} />
            {reason !== "quiet" && (
              <span className="shrink-0 whitespace-pre">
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
        <div className="relative z-10 ml-6 grid max-w-[calc(72ch+2*var(--gutter))] grid-cols-1 gap-3 px-(--gutter) pt-1 pb-4">
          {reason === "plan" ? (
            <Fragment key={question.id}>
              <PlanText text={question.body} workspaceId={workspace.id} />
              <PlanDecision plan={question} onSend={settle} />
            </Fragment>
          ) : (
            <>
              <div className="font-medium">
                <Markdown value={question.body} workspaceId={workspace.id} />
              </div>
              {question.explanation && (
                <Markdown value={question.explanation} workspaceId={workspace.id} />
              )}
              <Answers key={question.id} question={question} onSend={settle} />
            </>
          )}
        </div>
      )}
    </li>
  );
}

function agentNeedSentence(item: AgentNeed): string {
  switch (item.kind) {
    case "signed_out":
      return t("issues.needs.agent.signed_out", { program: item.program || t("common.agent") });
    case "runner_away":
      return t("issues.needs.agent.runner_away");
    case "disk_low":
      return t("issues.needs.agent.disk_low");
    case "unpushed":
      return t("issues.needs.agent.unpushed", { key: item.issue_key || "—" });
    case "proposal":
      return t("issues.needs.agent.proposal");
    case "brain_change":
      return t("issues.needs.agent.brain_change");
  }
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
  const actionLabel =
    item.kind === "brain_change"
      ? t("issues.needs.agent.openBrain")
      : isRunner
        ? t("issues.needs.agent.openRunners")
        : t("issues.needs.agent.openAgents");

  const meta = [item.reason, item.next_step].filter(Boolean).join(" · ");

  const content = (
    <>
      <Icon aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1">
        <span className="block truncate">{agentNeedSentence(item)}</span>
        <span className="flex min-w-0 text-muted-foreground text-xs tabular-nums">
          <span className="truncate">{meta}</span>
          <span className="shrink-0 whitespace-pre">
            {" · "}
            <RelativeTime short value={item.since} />
          </span>
        </span>
      </span>
      <span className="shrink-0 text-muted-foreground text-xs">{actionLabel}</span>
    </>
  );

  const className = cn(
    needRowClass,
    "outline-none hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:bg-muted",
  );

  if (isRunner || !project) {
    return (
      <li>
        <Link to="/settings/runners" className={className}>
          {content}
        </Link>
      </li>
    );
  }

  return (
    <li>
      <Link
        to="/w/$slug/p/$projectKey/agents"
        params={{ slug: workspace.slug, projectKey: project.key }}
        search={
          item.kind === "brain_change"
            ? { agent: item.agent_id, tab: "brain", view: "list" }
            : { view: "list" }
        }
        className={className}
      >
        {content}
      </Link>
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
function About({ need: { reason, issue, question, detail, next_step: nextStep } }: { need: Need }) {
  const workspace = useWorkspace();
  const findUser = useFindUser(workspace.id);
  const project = useProjects(workspace.id).data?.find(({ id }) => id === issue.project_id);
  const assignee = findUser(issue.assignee_id);
  const name = assignee?.name ?? t("common.agent");
  const text = () => {
    switch (reason) {
      case "question":
      case "plan":
        return t(`issues.needs.${reason}`, {
          name: creditName(findUser(question?.asked_by), question?.imported_name ?? null),
        });
      case "waiting":
      case "failed":
        return [detail || t(`issues.needs.${reason}`, { name }), nextStep]
          .filter(Boolean)
          .join(" · ");
      case "quiet":
        return t("issues.needs.quiet", {
          name,
          when: formatRelative(issue.agent_seen_at ?? issue.updated_at),
        });
      case "status": {
        const status = project?.statuses.find(({ id }) => id === issue.status_id);
        return [status?.name, assignee?.name].filter(Boolean).join(" · ");
      }
      default:
        return t(`issues.needs.${reason}`, { name });
    }
  };
  return <span className="truncate">{text()}</span>;
}

const noNeeds: Need[] = [];
