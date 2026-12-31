import { slug } from "./env";

const workspace = `/w/${slug}`;
const project = `${workspace}/p/APP`;
const settings = `/settings/w/${slug}`;
const under = (base: string, names: string) => names.split(" ").map((name) => `${base}/${name}`);

/** The address of every screen for people who are signed in. */
export const screens = [
  workspace,
  ...under(
    workspace,
    "projects inbox needs-you my-issues issues search?q=order activity whats-new trash wiki issue/APP-1",
  ),
  ...under(
    project,
    "board list backlog calendar timeline sprints releases reports wiki from-github board?issue=APP-2",
  ),
  ...under("/settings", "profile preferences notifications security calendar api-keys"),
  ...under(
    settings,
    "general members agents labels standards templates github transfer transfer/jira",
  ),
  ...under(
    `${settings}/p/APP`,
    "general access agents workflow transitions fields standards issue-templates sprints releases code automations automations/new",
  ),
  ...under("/settings/admin", "overview users workspaces audit system settings webhooks"),
];

/** Those for people without a session. */
export const guestScreens = [
  "/sign-in",
  "/register",
  "/forgot-password",
  "/reset-password?token=none",
  "/verify-email?token=none",
  "/invite/none",
  "/public/none",
  "/public/spaces/none",
  "/public/none/releases",
];
