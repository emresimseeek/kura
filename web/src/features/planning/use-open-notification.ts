import { useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useMarkRead } from "@/api/planning";
import { projectQuery, useProjects } from "@/api/projects";
import { atHand } from "@/api/query-client";
import type { Notification } from "@/api/types";
import { useWorkspaces } from "@/api/workspaces";
import { openIssue } from "@/features/issues";
import { openReportDialog, useWorkspace } from "@/features/shell";
import { gitNotice, runnerNotice } from "./notification-text";

const standaloneQuestionKinds = new Set([
  "agent.asked",
  "agent.answered",
  "agent.withdrew",
  "agent.passed_question",
  "agent.passed_plan",
  "agent.messaged",
  "question.answered",
  "question.corrected",
  "question.plan_decided",
  "question.asked_back",
  "question.noted",
  "question.closed",
]);

/** Marks a notification as read and opens what it is about. */
export function useOpenNotification(): (item: Notification) => void {
  const here = useWorkspace();
  const { data: workspaces = [] } = useWorkspaces();
  const { data: projects = [] } = useProjects(here.id, { archived: true });
  const queryClient = useQueryClient();
  const mark = useMarkRead({ background: true });
  const navigate = useNavigate();
  return (item) => {
    if (item.read_at === null) mark.mutate({ ids: [item.id] });
    if (item.event.kind.startsWith("report.")) {
      openReportDialog();
      return;
    }
    const git = gitNotice(item);
    if (git) {
      const place = workspaces.find((workspace) => workspace.id === git.workspace_id);
      if (place) void navigate({ to: "/settings/w/$slug/github", params: { slug: place.slug } });
      return;
    }
    const runner = runnerNotice(item);
    if (runner) {
      if (
        (item.event.kind === "runner.brain_pending" ||
          item.event.kind === "runner.limit_reached") &&
        runner.project_id
      ) {
        const targetTab = item.event.kind === "runner.limit_reached" ? "runs" : "brain";
        const openAgent = (slug: string, projectKey: string) =>
          void navigate({
            to: "/w/$slug/p/$projectKey/agents",
            params: { slug, projectKey },
            search: { agent: runner.agent_id || undefined, tab: targetTab },
          });
        const local = projects.find((project) => project.id === runner.project_id);
        if (local) {
          openAgent(here.slug, local.key);
          return;
        }
        void atHand(queryClient, projectQuery(runner.project_id)).then(
          (project) => {
            const place = workspaces.find((workspace) => workspace.id === project.workspace_id);
            if (place) openAgent(place.slug, project.key);
            else void navigate({ to: "/settings/runners" });
          },
          () => {
            void navigate({ to: "/settings/runners" });
          },
        );
        return;
      }
      void navigate({ to: "/settings/runners" });
      return;
    }
    if (item.details) {
      void navigate({ to: "/settings/admin/system" });
      return;
    }
    const {
      kind,
      issue_id: issue,
      page_id: page,
      project_id: projectId,
      workspace_id: workspaceId,
      field,
      new_value: newValue,
    } = item.event;
    if (kind === "repository.moved") {
      const slug = workspaces.find((workspace) => workspace.id === workspaceId)?.slug;
      if (slug && item.key) {
        void navigate({ to: "/w/$slug/p/$projectKey", params: { slug, projectKey: item.key } });
      }
      return;
    }
    if (kind === "agent.quiet" && !issue) {
      const slug = workspaces.find((workspace) => workspace.id === workspaceId)?.slug ?? here.slug;
      void navigate({ to: "/w/$slug/needs-you", params: { slug } });
      return;
    }
    if (kind.startsWith("automation.") && !issue && !page && projectId) {
      const openAutomations = (targetSlug: string, projectKey: string) =>
        item.automation_id
          ? void navigate({
              to: "/settings/w/$slug/p/$projectKey/automations/$automationId",
              params: { slug: targetSlug, projectKey, automationId: item.automation_id },
            })
          : void navigate({
              to: "/settings/w/$slug/p/$projectKey/automations",
              params: { slug: targetSlug, projectKey },
            });
      const local = projects.find((project) => project.id === projectId);
      if (local) {
        openAutomations(here.slug, local.key);
        return;
      }
      void atHand(queryClient, projectQuery(projectId)).then(
        (project) => {
          const place = workspaces.find((workspace) => workspace.id === project.workspace_id);
          if (place) openAutomations(place.slug, project.key);
        },
        () => {},
      );
      return;
    }
    if (issue && workspaceId === here.id) openIssue(issue);
    else if (issue) {
      // The workspace is known here. The link without one would load the issue and the frame twice.
      const slug = workspaces.find((workspace) => workspace.id === workspaceId)?.slug;
      if (slug) {
        void navigate({ to: "/w/$slug/issue/$key", params: { slug, key: item.key ?? issue } });
      } else void navigate({ to: "/i/$ref", params: { ref: issue } });
    } else if (page) void navigate({ to: "/p/$id", params: { id: page } });
    else if (standaloneQuestionKinds.has(kind)) {
      const slug = workspaces.find((workspace) => workspace.id === workspaceId)?.slug ?? here.slug;
      const waitsForCaller =
        kind === "agent.asked" ||
        kind === "question.asked_back" ||
        (kind === "agent.answered" && field === "ask_back");
      if (waitsForCaller || !projectId) {
        void navigate({ to: "/w/$slug/needs-you", params: { slug } });
        return;
      }
      const openTalk = (targetSlug: string, projectKey: string) =>
        void navigate({
          to: "/w/$slug/p/$projectKey/agents",
          params: { slug: targetSlug, projectKey },
          search: { tab: "talk", question: newValue || undefined },
        });
      const local = projects.find((project) => project.id === projectId);
      if (local) {
        openTalk(here.slug, local.key);
        return;
      }
      void atHand(queryClient, projectQuery(projectId)).then(
        (project) => {
          const place = workspaces.find((workspace) => workspace.id === project.workspace_id);
          if (place) openTalk(place.slug, project.key);
          else void navigate({ to: "/w/$slug/needs-you", params: { slug } });
        },
        () => {
          void navigate({ to: "/w/$slug/needs-you", params: { slug } });
        },
      );
    }
  };
}
