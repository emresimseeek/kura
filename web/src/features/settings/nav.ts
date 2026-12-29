import {
  Activity,
  ArrowLeftRight,
  Bell,
  Bot,
  Building2,
  CalendarDays,
  FileText,
  FolderGit2,
  FolderTree,
  Gauge,
  GitBranch,
  Globe,
  IterationCw,
  KeyRound,
  LayoutTemplate,
  ListChecks,
  ListTree,
  type LucideIcon,
  Package,
  Plug,
  ScrollText,
  Server,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Tag,
  TextCursorInput,
  TriangleAlert,
  UserRound,
  Users,
  Webhook,
  Workflow,
  Zap,
} from "lucide-react";

/** The settings menu. Every entry has a route in src/router.tsx. */
export const accountPages = [
  { to: "/settings/profile", label: "settings.page.profile", icon: UserRound },
  { to: "/settings/preferences", label: "settings.page.preferences", icon: SlidersHorizontal },
  { to: "/settings/notifications", label: "settings.page.notifications", icon: Bell },
  { to: "/settings/security", label: "settings.page.security", icon: ShieldCheck },
  { to: "/settings/api-keys", label: "settings.page.apiKeys", icon: KeyRound },
  { to: "/settings/connect", label: "settings.page.connect", icon: Plug },
  { to: "/settings/runners", label: "settings.page.runners", icon: Server },
  { to: "/settings/mcp-servers", label: "settings.page.mcpServers", icon: Globe },
  { to: "/settings/calendar", label: "settings.page.calendar", icon: CalendarDays },
] as const;

export const workspacePages = [
  { to: "/settings/w/$slug/general", label: "settings.page.general", icon: Building2 },
  { to: "/settings/w/$slug/members", label: "settings.page.members", icon: Users },
  { to: "/settings/w/$slug/agents", label: "settings.page.agents", icon: Bot },
  {
    to: "/settings/w/$slug/connected-programs",
    label: "settings.page.connectedPrograms",
    icon: Plug,
  },
  { to: "/settings/w/$slug/labels", label: "settings.page.labels", icon: Tag },
  { to: "/settings/w/$slug/standards", label: "settings.page.standards", icon: ListChecks },
  { to: "/settings/w/$slug/templates", label: "settings.page.templates", icon: FileText },
  { to: "/settings/w/$slug/github", label: "settings.page.github", icon: FolderGit2 },
  { to: "/settings/w/$slug/transfer", label: "settings.page.transfer", icon: ArrowLeftRight },
] as const;

export const projectPages = [
  { to: "/settings/w/$slug/p/$projectKey/general", label: "settings.page.general", icon: Settings },
  { to: "/settings/w/$slug/p/$projectKey/access", label: "settings.page.access", icon: Users },
  { to: "/settings/w/$slug/p/$projectKey/agents", label: "settings.page.forAgents", icon: Bot },
  {
    to: "/settings/w/$slug/p/$projectKey/workflow",
    label: "settings.page.workflow",
    icon: ListTree,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/transitions",
    label: "settings.page.transitions",
    icon: Workflow,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/automations",
    label: "settings.page.automations",
    icon: Zap,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/fields",
    label: "settings.page.fields",
    icon: TextCursorInput,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/standards",
    label: "settings.page.standards",
    icon: ListChecks,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/issue-templates",
    label: "settings.page.issueTemplates",
    icon: LayoutTemplate,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/sprints",
    label: "settings.page.sprints",
    icon: IterationCw,
  },
  {
    to: "/settings/w/$slug/p/$projectKey/releases",
    label: "settings.page.releases",
    icon: Package,
  },
  { to: "/settings/w/$slug/p/$projectKey/code", label: "settings.page.code", icon: GitBranch },
  {
    to: "/settings/w/$slug/p/$projectKey/error-sources",
    label: "settings.page.errorSources",
    icon: TriangleAlert,
  },
] as const;

export const adminPages = [
  { to: "/settings/admin/overview", label: "settings.page.overview", icon: Gauge },
  { to: "/settings/admin/users", label: "settings.page.users", icon: Users },
  { to: "/settings/admin/workspaces", label: "settings.page.workspaces", icon: FolderTree },
  { to: "/settings/admin/audit", label: "settings.page.audit", icon: ScrollText },
  { to: "/settings/admin/system", label: "settings.page.system", icon: Activity },
  { to: "/settings/admin/settings", label: "settings.page.settings", icon: Settings },
  { to: "/settings/admin/webhooks", label: "settings.page.webhooks", icon: Webhook },
] as const;

export type SettingsPage = { icon: LucideIcon } & (
  | (typeof accountPages)[number]
  | (typeof workspacePages)[number]
  | (typeof projectPages)[number]
  | (typeof adminPages)[number]
);
