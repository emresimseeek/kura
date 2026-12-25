import {
  BookOpen,
  Bot,
  CalendarDays,
  ChartNoAxesGantt,
  ChartSpline,
  CircleDashed,
  Columns3,
  IterationCw,
  Package,
  Rows3,
} from "lucide-react";
import { canWriteProject } from "@/api/projects";
import type { Project } from "@/api/types";

const views = [
  {
    to: "/w/$slug/p/$projectKey/board",
    label: "common.nav.board",
    icon: Columns3,
    shortcut: "goBoard",
  },
  { to: "/w/$slug/p/$projectKey/list", label: "common.nav.list", icon: Rows3, shortcut: "goList" },
  {
    to: "/w/$slug/p/$projectKey/backlog",
    label: "common.nav.backlog",
    icon: CircleDashed,
    shortcut: "goBacklog",
  },
  {
    to: "/w/$slug/p/$projectKey/calendar",
    label: "common.nav.calendar",
    icon: CalendarDays,
    shortcut: "goCalendar",
  },
  {
    to: "/w/$slug/p/$projectKey/timeline",
    label: "common.nav.timeline",
    icon: ChartNoAxesGantt,
    shortcut: "goTimeline",
  },
  {
    to: "/w/$slug/p/$projectKey/sprints",
    label: "common.nav.sprints",
    icon: IterationCw,
    shortcut: "goSprints",
  },
  {
    to: "/w/$slug/p/$projectKey/agents",
    label: "common.nav.agents",
    icon: Bot,
    shortcut: "goAgents",
  },
  {
    to: "/w/$slug/p/$projectKey/releases",
    label: "planning.release.title",
    icon: Package,
    shortcut: "goReleases",
  },
  {
    to: "/w/$slug/p/$projectKey/reports",
    label: "common.nav.reports",
    icon: ChartSpline,
    shortcut: "goReports",
  },
  {
    to: "/w/$slug/p/$projectKey/wiki/{-$pageId}",
    label: "common.nav.wiki",
    icon: BookOpen,
    shortcut: "goWiki",
  },
] as const;

/** The pages of a project in sidebar order. Sprints and Agents only appear when allowed. */
export function projectViews(project: Pick<Project, "sprints_enabled" | "access" | "archived_at">) {
  return views.filter((view) => {
    if (view.label === "common.nav.sprints") return project.sprints_enabled;
    if (view.label === "common.nav.agents") return canWriteProject(project);
    return true;
  });
}
