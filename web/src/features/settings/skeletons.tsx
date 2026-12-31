import { useQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { Eye, Package, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { type ReactNode, useEffect } from "react";
import { accountQuery } from "@/api/account";
import { instanceQuery } from "@/api/instance";
import { limits } from "@/api/limits";
import { canManageProject, canWriteProject } from "@/api/projects";
import type { ProjectDetail } from "@/api/types";
import { canManageWorkspace, canWriteWorkspace, workspacesQuery } from "@/api/workspaces";
import { Actions, Section, SplitPage } from "@/components/layout";
import { SearchField } from "@/components/search-field";
import {
  Allowed,
  Blank,
  ChoiceSkeleton,
  Line,
  Loading,
  range,
  TextSkeleton,
  Waiting,
  widthOf,
} from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { TransferSkeleton } from "@/features/planning/skeletons";
import { lastWorkspace, useKnownProject, useKnownWorkspace } from "@/features/shell/scope";
import { SidebarNav } from "@/features/shell/sidebar-nav";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { accents, codeFonts, fonts, grounds, modes } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { AgentsHint } from "./components/agents-hint";
import {
  CallTableHead,
  callRowClass,
  fromMedium,
  fromWide,
  GroupedKeyHead,
  groupedKeyFromMedium,
  groupedKeyFromWide,
  groupedKeyGrid,
  KeyFact,
  keyFactsClass,
  onlyColumn,
  WideTable,
} from "./components/key-table";
import { Facts, rowClass, rowsClass } from "./components/layout";
import {
  accentTileClass,
  checkRowClass,
  counts,
  entryActorClass,
  entryClass,
  entryTextClass,
  entryTimeClass,
  kinds,
  roleWidth,
  switchRowClass,
  tileClass,
  tileGrids,
  tileNameClass,
  tilePictureClass,
} from "./components/measures";
import {
  MenuGroup,
  menuChoiceClass,
  openWorkspace,
  ProjectGroupSkeleton,
  SettingsBack,
  settingsNav,
  showOpenPage,
  WorkspaceGroupSkeleton,
} from "./menu-group";
import { accountPages, adminPages } from "./nav";
import { SettingsPage } from "./settings-page";
import { offNote } from "./standards/off-note";

/*
 * The pages of the settings while they load. Below a list whose length is not known yet nothing
 * else stands, because it would move.
 */

/** Compare SettingsMenu. */
export function SettingsSidebarSkeleton() {
  const { slug, projectKey } = useParams({ strict: false });
  const workspaces = useQuery({ ...workspacesQuery, enabled: false }).data ?? [];
  const lastSlug = lastWorkspace.use();
  const workspace = openWorkspace(workspaces, slug, lastSlug);
  const isAdmin = useKnownAccount()?.is_admin;
  const slugOf = workspace?.slug ?? slug ?? lastSlug;
  // As the menu itself does, so that it does not move when it comes.
  // biome-ignore lint/correctness/useExhaustiveDependencies: the group of administrators comes later
  useEffect(showOpenPage, [isAdmin]);
  return (
    <>
      <SettingsBack />
      <SidebarNav label={t("settings.menu")} className={settingsNav}>
        <div data-settings-menu="" className="contents">
          <MenuGroup id="account" pages={accountPages} />
          <WorkspaceGroupSkeleton slug={slugOf}>
            {workspaces.length > 1 && (
              <ChoiceSkeleton className={menuChoiceClass}>{workspace?.name}</ChoiceSkeleton>
            )}
          </WorkspaceGroupSkeleton>
          <ProjectGroupSkeleton slug={slugOf} projectKey={projectKey} />
          {isAdmin && <MenuGroup id="admin" pages={adminPages} />}
        </div>
      </SidebarNav>
    </>
  );
}

// Parts

function useManagesWorkspace(): boolean | undefined {
  const workspace = useKnownWorkspace();
  return workspace && canManageWorkspace(workspace);
}

function useManagesProject(): boolean | undefined {
  const project = useKnownProject();
  return project && canManageProject(project);
}

const readOnly = (manages: boolean | undefined) =>
  manages === false ? t("settings.readOnly") : undefined;

/** A field with its label. What it holds is grey, or nothing for one that is always empty first. */
function FieldSkeleton({
  label,
  description,
  tall,
}: {
  label: string;
  description?: ReactNode;
  /** For a text of several lines: true, or its least height. */
  tall?: boolean | string;
}) {
  return (
    <Field inert>
      <FieldLabel>{label}</FieldLabel>
      <div className="relative">
        {tall ? (
          <Textarea readOnly className={tall === true ? undefined : tall} />
        ) : (
          <Input readOnly />
        )}
        <Waiting className={cn("absolute inset-x-2.75", tall ? "top-2.25" : "top-1.5")}>
          <Line width="35%" />
        </Waiting>
      </div>
      {description && <FieldDescription>{description}</FieldDescription>}
    </Field>
  );
}

function ChoiceFieldSkeleton({ label, description }: { label: string; description?: ReactNode }) {
  return (
    <Field inert>
      <FieldLabel>{label}</FieldLabel>
      <ChoiceSkeleton className="w-full">
        <Waiting>
          <Line width={120} />
        </Waiting>
      </ChoiceSkeleton>
      {description && <FieldDescription>{description}</FieldDescription>}
    </Field>
  );
}

function SwitchSkeleton({ label, description }: { label: ReactNode; description?: ReactNode }) {
  return (
    <div className={switchRowClass}>
      <span className="min-w-0">
        <span className="font-medium">{label}</span>
        {description && <span className="block text-muted-foreground">{description}</span>}
      </span>
      <Waiting>
        <Skeleton className="h-[18.4px] w-8 rounded-full" />
      </Waiting>
    </div>
  );
}

/** A switch that lets people without an account read something, before its numbers are there. */
function PublicSwitchSkeleton({
  label,
  description,
  hidden,
  preview,
}: {
  label: string;
  description: string;
  hidden: string[];
  preview: string;
}) {
  return (
    <div className="grid min-w-0 grid-cols-1 gap-2">
      <SwitchSkeleton label={label} description={description} />
      <Waiting className="flex h-5 items-center">
        <Line width={220} />
      </Waiting>
      {hidden.map((sentence) => (
        <p key={sentence} className="text-muted-foreground">
          {sentence}
        </p>
      ))}
      <Button variant="outline" size="sm" className="justify-self-start">
        <Eye aria-hidden="true" />
        {preview}
      </Button>
    </div>
  );
}

const publicWikiSkeleton = (label: string) => (
  <PublicSwitchSkeleton
    label={label}
    description={`${t("wiki.public.switchDescription")} ${t("wiki.public.singlePages")}`}
    hidden={[t("wiki.public.hidden"), t("wiki.public.unfiltered")]}
    preview={t("wiki.public.previewOpen")}
  />
);

function CheckSkeleton({ label, description }: { label: string; description?: ReactNode }) {
  return (
    <div className={checkRowClass}>
      <Waiting className="mt-0.5">
        <Skeleton className="size-4" />
      </Waiting>
      <span className="min-w-0">
        {label}
        {description && <span className="block text-muted-foreground">{description}</span>}
      </span>
    </div>
  );
}

/** Icons at the end of a row. */
function IconsSkeleton({ icons }: { icons: number }) {
  return range(icons).map((icon) => (
    <span
      key={icon}
      className="flex size-7 shrink-0 items-center justify-center text-muted-foreground [--pull:6px]"
    >
      <Skeleton className="size-4" />
    </span>
  ));
}

/** Compare Rows. */
export function RowsSkeleton({
  rows = 3,
  two,
  handle,
  picture,
  role,
  icons = 0,
}: {
  rows?: number;
  /** Before the row is something to move it by. */
  handle?: boolean;
  /** Below the name stands what is known about it. */
  two?: boolean;
  /** Size of the picture before the name, such as size-5. */
  picture?: string;
  /** Before the icons the role can be chosen. */
  role?: boolean;
  /** Buttons at the end of a row. */
  icons?: number;
}) {
  return (
    <Loading className={rowsClass}>
      {range(rows).map((row) => (
        <div key={row} className={rowClass}>
          {handle && <span className="size-4 shrink-0" />}
          {picture && <Skeleton className={cn("shrink-0", picture)} />}
          <span className={cn("min-w-0 flex-1", two && "py-1")}>
            <Line width={widthOf(row, 20, 45)} />
            {two && <Line small width={widthOf(row + 1, 25, 60)} />}
          </span>
          {(role || icons > 0) && (
            <Actions>
              {role && <ChoiceSkeleton className={roleWidth}>{<Line width={52} />}</ChoiceSkeleton>}
              <IconsSkeleton icons={icons} />
            </Actions>
          )}
        </div>
      ))}
    </Loading>
  );
}

/** What is known by name but not by value. Compare Facts. */
function FactsSkeleton({ labels }: { labels: string[] }) {
  return (
    <Loading>
      <Facts
        items={labels.map((label, index) => [
          label,
          <Line key={label} width={40 + ((index * 23) % 60)} />,
        ])}
      />
    </Loading>
  );
}

/** Something that cannot be undone, or its like: what it does and a button. */
function ActSkeleton({ title, description }: { title: string; description: string }) {
  return (
    <Section title={title} description={description}>
      <Button variant="outline" inert>
        {title}
      </Button>
    </Section>
  );
}

// Account

/** Without an account of this browser nobody is asked. The routes above do that. */
const useKnownAccount = () => useQuery({ ...accountQuery, enabled: false }).data;

export function ProfileScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.profile")}>
      <div className="grid gap-4">
        <fieldset className="grid gap-2">
          <legend className="mb-2 font-medium">{t("settings.profile.avatar")}</legend>
          <div className="flex flex-wrap items-center gap-3">
            <Waiting>
              <Skeleton className="size-16 rounded-full" />
            </Waiting>
            <Button variant="outline">{t("settings.profile.upload")}</Button>
          </div>
        </fieldset>
        <div className="grid gap-4">
          <FieldSkeleton label={t("settings.name")} />
          <FieldSkeleton label={t("settings.email")} />
          <div>
            <Button>{t("settings.profile.saveName")}</Button>
          </div>
        </div>
      </div>
      <ActSkeleton
        title={t("settings.profile.delete")}
        description={t("settings.profile.deleteHint")}
      />
    </SettingsPage>
  );
}

/** Names of fonts are written in the fonts themselves, which come later. */
function TilesSkeleton({
  label,
  className,
  tile,
  names,
}: {
  label: string;
  className: string;
  tile?: string;
  names: (string | undefined)[];
}) {
  return (
    <div className="grid gap-2">
      <span className="font-medium">{label}</span>
      <div className={cn("grid gap-2", className)}>
        {names.map((name, index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: the same ones each time
          <div key={index} className={cn(tileClass, tile)}>
            <Waiting className={tilePictureClass}>
              <Skeleton className="flex-1" />
            </Waiting>
            {name === undefined ? (
              <Waiting>
                <Line width="60%" />
              </Waiting>
            ) : (
              <span className={cn(tileNameClass, !tile && "text-center")}>{name}</span>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

export function PreferencesScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.preferences")}>
      <Section
        title={t("settings.preferences.appearance")}
        description={t("settings.preferences.appearanceHint")}
        actions={
          <Blank>
            <Button variant="ghost" edge="end">
              {t("settings.preferences.appearanceReset")}
            </Button>
          </Blank>
        }
      >
        <div className="grid gap-4 pt-2">
          <TilesSkeleton
            label={t("settings.preferences.mode")}
            className={tileGrids.mode}
            names={modes.map((mode) => t(`common.theme.${mode}`))}
          />
          <TilesSkeleton
            label={t("settings.preferences.ground")}
            className={tileGrids.ground}
            names={grounds.map((ground) => t(`settings.preferences.ground.${ground}`))}
          />
          <TilesSkeleton
            label={t("settings.preferences.accent")}
            className={tileGrids.accent}
            tile={accentTileClass}
            names={accents.map((accent) => t(`settings.preferences.accent.${accent}`))}
          />
          <TilesSkeleton
            label={t("settings.preferences.font")}
            className={tileGrids.font}
            names={fonts.map(() => undefined)}
          />
          <TilesSkeleton
            label={t("settings.preferences.codeFont")}
            className={tileGrids.codeFont}
            names={codeFonts.map(() => undefined)}
          />
        </div>
      </Section>
      <Section title={t("settings.preferences.general")}>
        <FieldGroup>
          <ChoiceFieldSkeleton label={t("settings.preferences.language")} />
          <ChoiceFieldSkeleton
            label={t("settings.preferences.timeZone")}
            description={t("settings.preferences.timeZoneHint")}
          />
          <ChoiceFieldSkeleton label={t("settings.preferences.weekStart")} />
          <ChoiceFieldSkeleton
            label={t("settings.preferences.projectView")}
            description={t("settings.preferences.projectViewHint")}
          />
          <SwitchSkeleton
            label={t("settings.preferences.showGitHubStar")}
            description={t("settings.preferences.showGitHubStarHint")}
          />
        </FieldGroup>
      </Section>
    </SettingsPage>
  );
}

export function NotificationsSkeleton() {
  const email = useQuery({ ...instanceQuery, enabled: false }).data?.email ?? true;
  const workspaces = useQuery({ ...workspacesQuery, enabled: false }).data;
  return (
    <>
      <Section title={t("settings.notifications.kinds")}>
        <FieldGroup>
          <div className="flex flex-col gap-2">
            {kinds.map((kind) => (
              <CheckSkeleton key={kind} label={t(`settings.notifications.kind.${kind}`)} />
            ))}
          </div>
          <SwitchSkeleton
            label={t("settings.notifications.email")}
            description={email ? undefined : t("settings.notifications.noEmail")}
          />
          <ChoiceFieldSkeleton label={t("settings.notifications.reminder")} />
        </FieldGroup>
      </Section>
      <Section title={t("settings.notifications.perWorkspace")}>
        <RowsSkeleton two rows={workspaces?.length ?? 2} icons={1} />
      </Section>
    </>
  );
}

export function NotificationsScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.notifications")}>
      <NotificationsSkeleton />
    </SettingsPage>
  );
}

export function SecurityScreenSkeleton() {
  const account = useKnownAccount();
  const hasPassword = account?.has_password ?? true;
  return (
    <SettingsPage title={t("settings.page.security")}>
      <Section title={t("settings.security.password")}>
        <div className="grid gap-4">
          {hasPassword && <TextField label={t("settings.security.current")} />}
          <TextField label={t("auth.newPassword")} description={t("auth.passwordHint")} />
          <div>
            <Button>
              {hasPassword
                ? t("settings.security.changePassword")
                : t("settings.security.setPassword")}
            </Button>
          </div>
        </div>
      </Section>
      <Section
        title={t("settings.security.twoFactor")}
        description={t("settings.security.twoFactorHint")}
      >
        <Blank className="justify-self-start">
          <Button variant="outline">{t("settings.security.turnOn")}</Button>
        </Blank>
      </Section>
    </SettingsPage>
  );
}

const Cell = ({ className, width = "70%" }: { className?: string; width?: string }) => (
  <TableCell className={className}>
    <Line width={width} />
  </TableCell>
);

function KeyGroupSkeleton({
  rows,
  picture = "size-5 rounded-sm",
  role = false,
}: {
  rows: number;
  picture?: string;
  role?: boolean;
}) {
  return (
    <div className="pt-4 pb-3 first:pt-2">
      <div className={rowClass}>
        <Skeleton className={cn("shrink-0", picture)} />
        <span className="min-w-0 flex-1">
          <Line width="30%" />
        </span>
        {role && (
          <Actions>
            <ChoiceSkeleton className={roleWidth}>
              <Line width={52} />
            </ChoiceSkeleton>
            <IconsSkeleton icons={1} />
          </Actions>
        )}
      </div>
      <div className="mt-1 divide-y divide-border/60 border-t border-border/60">
        {range(rows).map((row) => (
          <div key={row} className={cn(groupedKeyGrid, "min-h-13 py-2 pl-7")}>
            <div>
              <Line width={widthOf(row, 40, 75)} />
              <Line small width="50%" />
            </div>
            <div className={groupedKeyFromMedium}>
              <Line width="60%" />
              <Line small width="80%" className="pt-0.5" />
            </div>
            <div className={groupedKeyFromMedium}>
              <Line width="85%" />
              <Line small width="50%" />
            </div>
            <div className={groupedKeyFromWide}>
              <Line width="70%" />
            </div>
            <div className={groupedKeyFromMedium}>
              <Line width="70%" />
            </div>
            <div />
          </div>
        ))}
      </div>
    </div>
  );
}

export function KeysSkeleton() {
  return (
    <Loading inert className="flex min-h-0 grow flex-col gap-4">
      <div className="flex min-h-8 shrink-0 flex-wrap items-center gap-x-4 gap-y-2">
        <ChoiceSkeleton className="w-60 @max-xl:w-full" />
      </div>
      <div className="@container min-w-0">
        <GroupedKeyHead />
        <div className="divide-y">
          <KeyGroupSkeleton rows={2} picture="size-5 rounded-full" />
          <KeyGroupSkeleton rows={2} />
        </div>
      </div>
    </Loading>
  );
}

export function ApiKeysScreenSkeleton() {
  return (
    <SettingsPage
      fill
      title={t("settings.page.apiKeys")}
      description={<AgentsHint />}
      actions={
        <Button>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.keys.create")}
        </Button>
      }
    >
      <KeysSkeleton />
    </SettingsPage>
  );
}

/** Runners list skeleton. Compare RunnersRoute. */
export function RunnersScreenSkeleton({ inline = false }: { inline?: boolean } = {}) {
  const body = (
    <Loading className="w-full divide-y">
      {range(2).map((row) => (
        <div key={row} className="grid gap-4 py-7 first:pt-2">
          <div className="flex items-center justify-between gap-3">
            <div className="grid gap-1.5">
              <Line width={160} />
              <Line small width={240} />
            </div>
            <Skeleton className="h-8 w-20 rounded-md" />
          </div>
          {row === 0 &&
            range(3).map((item) => (
              <div key={item} className="flex h-14 items-center gap-3 border-t">
                <Skeleton className="size-8 rounded-[10px]" />
                <div className="grid flex-1 gap-1.5">
                  <Line width={120} />
                  <Line small width={72} />
                </div>
                <Line small width={64} />
              </div>
            ))}
        </div>
      ))}
    </Loading>
  );
  if (inline) return body;
  return <SettingsPage title={t("agents.runners.title")}>{body}</SettingsPage>;
}

export function ConnectScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.connect")}>
      <Loading inert className="grid w-full max-w-[760px] gap-9 py-2">
        {[1, 2, 3].map((step) => (
          <div key={step} className="grid grid-cols-[28px_minmax(0,1fr)] gap-x-4">
            <div className="size-7 rounded-full border border-foreground/20" />
            <div className="grid gap-3">
              <Line width={180} />
              <div className={step === 2 ? "h-18 rounded-[9px] border" : "h-10"} />
            </div>
          </div>
        ))}
      </Loading>
    </SettingsPage>
  );
}

export function MCPServersScreenSkeleton() {
  return (
    <SettingsPage
      title={t("agents.mcp.title")}
      actions={
        <Button size="sm">
          <Plus aria-hidden="true" className="bar-icon" />
          {t("agents.mcp.add")}
        </Button>
      }
    >
      <RowsSkeleton two rows={2} icons={2} />
    </SettingsPage>
  );
}

export function ProjectErrorSourcesScreenSkeleton() {
  return (
    <SettingsPage title={t("agents.errorSources.title")}>
      <RowsSkeleton two rows={2} icons={2} />
    </SettingsPage>
  );
}

/** What a key did. Compare Record. */
export function CallsSkeleton() {
  return (
    <Loading inert className="contents">
      <WideTable label={t("keys.record")}>
        <CallTableHead />
        <TableBody>
          {range(8).map((row) => (
            <TableRow key={row} className={cn(callRowClass, "hover:bg-transparent")}>
              <Cell className={fromMedium} />
              <TableCell className={onlyColumn}>
                <Line width={widthOf(row, 45, 85)} />
                <Line width="60%" className="@4xl:hidden" />
                <Line small width="50%" className="@2xl:hidden" />
              </TableCell>
              <Cell className={fromWide} />
              <Cell className={fromMedium} width="40%" />
              <TableCell className={fromMedium}>
                <Line width="60%" />
                <Line small width="45%" />
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </WideTable>
    </Loading>
  );
}

export function ApiKeySkeleton() {
  const facts = [
    t("keys.key"),
    t("keys.owner"),
    t("keys.access"),
    t("settings.keys.projects"),
    t("keys.lastUse"),
    t("keys.expires"),
  ];
  return (
    <>
      <dl className={keyFactsClass}>
        {facts.map((label, index) => (
          <KeyFact key={label} label={label}>
            <Waiting>
              <Line width={widthOf(index, 45, 80)} />
              {index > 3 && <Line small width="60%" />}
            </Waiting>
          </KeyFact>
        ))}
      </dl>
      <section className="flex min-h-0 grow flex-col gap-4">
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <ToggleGroup type="single" variant="outline" spacing={0} value="all" inert>
            {(["all", "writes", "errors"] as const).map((item) => (
              <ToggleGroupItem key={item} value={item}>
                {t(`keys.only.${item}`)}
              </ToggleGroupItem>
            ))}
          </ToggleGroup>
          <p className="text-muted-foreground text-xs">{t("keys.recordKept")}</p>
        </div>
        <CallsSkeleton />
      </section>
    </>
  );
}

export function ApiKeyScreenSkeleton() {
  return (
    <SettingsPage
      fill="beside"
      title={t("settings.page.apiKeys")}
      unplaced
      actions={[Pencil, Trash2].map((Icon) => (
        <Blank key={Icon.displayName}>
          <Button variant="ghost" size="icon-sm">
            <Icon aria-hidden="true" />
          </Button>
        </Blank>
      ))}
    >
      <ApiKeySkeleton />
    </SettingsPage>
  );
}

export function CalendarFeedSkeleton() {
  return (
    <div className="grid grid-cols-1 gap-4">
      <ChoiceFieldSkeleton label={t("settings.calendar.scope")} />
      <Blank className="justify-self-start">
        <Button>{t("settings.calendar.create")}</Button>
      </Blank>
    </div>
  );
}

export function CalendarFeedScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.calendar")} description={t("settings.calendar.hint")}>
      <CalendarFeedSkeleton />
    </SettingsPage>
  );
}

// Workspace

export function WorkspaceGeneralScreenSkeleton() {
  const workspace = useKnownWorkspace();
  return (
    <SettingsPage title={t("settings.page.general")} description={readOnly(useManagesWorkspace())}>
      <div className="grid gap-4">
        <FieldSkeleton label={t("settings.name")} />
        <FieldSkeleton
          label={t("settings.workspace.slug")}
          description={t("settings.workspace.slugHint")}
        />
        <FieldSkeleton tall label={t("settings.description")} />
        <div>
          <Button>{t("settings.workspace.save")}</Button>
        </div>
      </div>
      {workspace && canManageWorkspace(workspace) && (
        <Section title={t("wiki.public.section")}>
          {publicWikiSkeleton(t("wiki.public.sharedSwitch"))}
        </Section>
      )}
      <ActSkeleton
        title={t("settings.workspace.leave")}
        description={t("settings.workspace.leaveHint")}
      />
      {workspace?.role === "owner" && (
        <ActSkeleton
          title={t("settings.workspace.delete")}
          description={t("settings.workspace.deleteHint")}
        />
      )}
    </SettingsPage>
  );
}

export const MembersSkeleton = ({ role = true }: { role?: boolean }) => (
  <RowsSkeleton two rows={5} picture="size-5 rounded-full" role={role} icons={role ? 1 : 0} />
);

export function WorkspaceMembersScreenSkeleton() {
  const workspace = useKnownWorkspace();
  const manages = useManagesWorkspace();
  return (
    <SettingsPage
      title={t("settings.page.members")}
      description={
        workspace ? (
          <>
            {!manages && `${t("settings.readOnly")} `}
            <AgentsHint workspace={workspace} />
          </>
        ) : (
          t("settings.agents.where")
        )
      }
      actions={
        <Allowed when={manages}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.members.invite")}
          </Button>
        </Allowed>
      }
    >
      <MembersSkeleton role={manages} />
    </SettingsPage>
  );
}

export const AgentsSkeleton = () => (
  <Loading inert className="@container min-w-0">
    <div className="grid h-9 grid-cols-[minmax(0,1.1fr)_minmax(0,1.5fr)_minmax(0,0.8fr)_minmax(0,1fr)_minmax(0,1.3fr)_2rem] items-center gap-4 border-b @max-xl:hidden">
      {range(5).map((i) => (
        <Skeleton key={i} className="h-3 w-16" />
      ))}
    </div>
    <div className="divide-y">
      {range(3).map((i) => (
        <div
          key={i}
          className="grid min-h-14 grid-cols-[minmax(0,1.1fr)_minmax(0,1.5fr)_minmax(0,0.8fr)_minmax(0,1fr)_minmax(0,1.3fr)_2rem] items-center gap-4 py-2 @max-xl:grid-cols-1"
        >
          <div className="flex items-center gap-3">
            <Skeleton className="size-[18px] shrink-0 rounded-sm" />
            <Skeleton className="h-3.5 w-24" />
          </div>
          <Skeleton className="h-3.5 w-32 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-16 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-20 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-24 @max-xl:hidden" />
          <Skeleton className="size-4 justify-self-end @max-xl:hidden" />
        </div>
      ))}
    </div>
  </Loading>
);

export const ConnectedProgramsSkeleton = () => (
  <Loading inert className="@container min-w-0">
    <div className="grid h-9 grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_2rem] items-center gap-4 border-b @max-xl:hidden">
      {range(5).map((i) => (
        <Skeleton key={i} className="h-3 w-16" />
      ))}
    </div>
    <div className="divide-y">
      {range(4).map((i) => (
        <div
          key={i}
          className="grid min-h-12 grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_2rem] items-center gap-4 py-2 @max-xl:grid-cols-1"
        >
          <div className="flex items-center gap-3">
            <Skeleton className="size-[18px] shrink-0 rounded-sm" />
            <Skeleton className="h-3.5 w-24" />
          </div>
          <Skeleton className="h-3.5 w-16 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-20 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-20 @max-xl:hidden" />
          <Skeleton className="h-3.5 w-20 @max-xl:hidden" />
          <Skeleton className="size-4 justify-self-end @max-xl:hidden" />
        </div>
      ))}
    </div>
  </Loading>
);

/** Members who see only some projects cannot change what all share. That is known later. */
function useWritesShared(): boolean | undefined {
  const workspace = useKnownWorkspace();
  if (workspace && canManageWorkspace(workspace)) return true;
  return workspace && !canWriteWorkspace(workspace) ? false : undefined;
}

export function WorkspaceAgentsScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.agents")}
      actions={
        <Allowed when={useWritesShared()}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.agents.new")}
          </Button>
        </Allowed>
      }
    >
      <AgentsSkeleton />
    </SettingsPage>
  );
}

export function WorkspaceConnectedProgramsScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.connectedPrograms")}
      actions={
        <Allowed when={useWritesShared()}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.programs.connect")}
          </Button>
        </Allowed>
      }
    >
      <ConnectedProgramsSkeleton />
    </SettingsPage>
  );
}

export const LabelsSkeleton = () => <RowsSkeleton rows={8} icons={2} />;

export function WorkspaceLabelsScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.labels")}
      actions={
        <Allowed when={useWritesShared()}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.labels.create")}
          </Button>
        </Allowed>
      }
    >
      <LabelsSkeleton />
    </SettingsPage>
  );
}

export function WorkspaceGithubScreenSkeleton() {
  const manages = useManagesWorkspace();
  return (
    <SettingsPage
      title={t("settings.page.github")}
      description={manages === false ? t("git.managersOnly") : undefined}
      actions={
        <Allowed when={manages}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("git.connect")}
          </Button>
        </Allowed>
      }
    >
      {manages !== false && <RowsSkeleton two rows={2} icons={1} />}
    </SettingsPage>
  );
}

export const StandardsSkeleton = ({ picture, icons }: { picture?: string; icons?: number }) => (
  <RowsSkeleton two rows={4} picture={picture} icons={icons} />
);

export function WorkspaceStandardsScreenSkeleton() {
  const workspace = useKnownWorkspace();
  const manages = useManagesWorkspace();
  return (
    <SettingsPage
      title={t("settings.page.standards")}
      description={readOnly(manages)}
      actions={
        <Allowed when={manages}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("standards.list.add")}
          </Button>
        </Allowed>
      }
    >
      <SwitchSkeleton
        label={t("standards.switch.workspace")}
        description={t("standards.switch.workspaceHint")}
      />
      <SwitchSkeleton
        label={t("standards.dates.label")}
        description={`${t("standards.dates.hint")} ${t("standards.dates.every")}`}
      />
      <Section
        title={t("standards.list.title")}
        description={
          <>
            {t("standards.list.workspaceHint")}
            {workspace && !workspace.standards_enabled && ` ${offNote(workspace)}`}
          </>
        }
      >
        {/* The text above it is longer where standards are off. */}
        {workspace && <StandardsSkeleton icons={manages ? 2 : 1} />}
      </Section>
    </SettingsPage>
  );
}

/** The templates of one place, below the choice of it. */
export const TemplateRowsSkeleton = () => (
  <RowsSkeleton two handle rows={4} picture="size-4" icons={2} />
);

export function TemplatesSkeleton() {
  return (
    <div className="grid grid-cols-1 gap-4">
      <ChoiceSkeleton className="w-full">
        <Waiting>
          <Line width={160} />
        </Waiting>
      </ChoiceSkeleton>
      <TemplateRowsSkeleton />
    </div>
  );
}

export function WorkspaceTemplatesScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.templates")}
      actions={
        <Allowed when={useWritesShared()}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("wiki.templates.create")}
          </Button>
        </Allowed>
      }
    >
      <TemplatesSkeleton />
    </SettingsPage>
  );
}

export function WorkspaceTransferScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.transfer")}>
      <TransferSkeleton />
    </SettingsPage>
  );
}

export function WorkspaceTransferJiraScreenSkeleton() {
  return (
    <SettingsPage back title={t("imports.jira.title")}>
      <RowsSkeleton two rows={4} icons={0} />
    </SettingsPage>
  );
}

// Project

export function ProjectGeneralScreenSkeleton() {
  const manages = useManagesProject();
  return (
    <SettingsPage title={t("settings.page.general")} description={readOnly(manages)}>
      <div className="grid gap-4">
        <FieldSkeleton label={t("settings.name")} />
        <FieldSkeleton label={t("settings.project.key")} />
        <FieldSkeleton tall label={t("settings.description")} />
        {manages !== false && <ChoiceFieldSkeleton label={t("settings.icon")} />}
        <div>
          <Button>{t("settings.project.save")}</Button>
        </div>
      </div>
    </SettingsPage>
  );
}

export function ProjectAgentsScreenSkeleton() {
  const limit = formatNumber(limits.agentText);
  return (
    <SettingsPage title={t("settings.page.forAgents")} description={readOnly(useManagesProject())}>
      <div className="grid gap-4">
        <FieldSkeleton
          tall="min-h-60"
          label={t("settings.agentText.label")}
          description={
            <>
              {t("settings.agentText.hint")}{" "}
              {/* Keeps the place of the length, which can begin a line of its own. */}
              <span className="invisible whitespace-nowrap tabular-nums">
                {t("settings.agentText.length", { used: limit, limit })}
              </span>
            </>
          }
        />
        <div>
          <Button disabled>{t("settings.agentText.save")}</Button>
        </div>
      </div>
      <SwitchSkeleton
        label={t("settings.project.approval")}
        description={t("settings.project.approvalHint")}
      />
      <Section title={t("settings.planFirst.title")} description={t("settings.planFirst.hint")}>
        <div className="grid gap-4 pt-2">
          {/* As many as a new project has. */}
          {range(4).map((index) => (
            <SwitchSkeleton
              key={index}
              label={
                <Waiting>
                  <Line width={40 + ((index * 23) % 60)} />
                </Waiting>
              }
            />
          ))}
        </div>
      </Section>
      <ChoiceFieldSkeleton
        label={t("settings.quiet.after")}
        description={t("settings.quiet.afterHint")}
      />
      <SwitchSkeleton
        label={t("settings.quiet.takeBack")}
        description={
          <Blank className="shrink">
            {t("settings.quiet.takeBackHint", { time: t("settings.quiet.hours", { count: 2 }) })}
          </Blank>
        }
      />
    </SettingsPage>
  );
}

export function MembersOfProjectSkeleton() {
  const project = useKnownProject();
  const manages = useManagesProject();
  // The members come with the project, their names later.
  const count = project && "members" in project ? (project as ProjectDetail).members.length : 3;
  return (
    <RowsSkeleton
      rows={count}
      picture="size-5 rounded-full"
      role={manages !== false}
      icons={manages === false ? 0 : 1}
    />
  );
}

export function ProjectAccessScreenSkeleton() {
  const manages = useManagesProject();
  const project = useKnownProject();
  const isPublic = project?.visibility === "public";
  return (
    <SettingsPage title={t("settings.page.access")} description={readOnly(manages)}>
      <div className="grid gap-4">
        <ChoiceFieldSkeleton label={t("settings.access.visibility")} />
        {isPublic && (
          <Field>
            <FieldLabel>{t("settings.access.publicLink")}</FieldLabel>
            <Skeleton className="h-8 rounded-lg" />
          </Field>
        )}
      </div>
      {manages && project?.archived_at === null && (
        <Section title={t("wiki.public.section")}>
          <div className="grid min-w-0 grid-cols-1 gap-6">
            {publicWikiSkeleton(t("wiki.public.switch"))}
            <PublicSwitchSkeleton
              label={t("planning.public.releases.switch")}
              description={t("planning.public.releases.switchDescription")}
              hidden={[t("planning.public.releases.draftsEmpty")]}
              preview={t("planning.public.releases.previewOpen")}
            />
          </div>
        </Section>
      )}
      <Section
        title={t("settings.access.members")}
        actions={
          <Allowed when={manages}>
            <Button variant="outline" size="sm">
              {t("settings.access.add")}
            </Button>
          </Allowed>
        }
      >
        <MembersOfProjectSkeleton />
      </Section>
    </SettingsPage>
  );
}

export function ProjectWorkflowScreenSkeleton() {
  const manages = useManagesProject();
  return (
    <SettingsPage title={t("settings.page.workflow")} description={readOnly(manages)}>
      <Section
        title={t("settings.workflow.statuses")}
        actions={
          <Allowed when={manages}>
            <Button variant="outline" size="sm">
              {t("settings.workflow.addStatus")}
            </Button>
          </Allowed>
        }
      >
        <RowsSkeleton
          handle={manages !== false}
          rows={5}
          picture="size-4"
          icons={manages === false ? 0 : 2}
        />
      </Section>
    </SettingsPage>
  );
}

export function ProjectTransitionsScreenSkeleton() {
  const manages = useManagesProject();
  return (
    <SettingsPage
      fill
      title={t("settings.page.transitions")}
      description={readOnly(manages) ?? t("settings.transitions.hint")}
    >
      <Table>
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            <TableHead>{t("settings.transitions.from")}</TableHead>
            {range(5).map((status) => (
              <TableHead key={status} className="px-1">
                <Waiting>
                  <Line width={72} />
                </Waiting>
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {range(6).map((from) => (
            <TableRow key={from} className="hover:bg-transparent">
              <TableHead>
                <Waiting>
                  <Line width={72} />
                </Waiting>
              </TableHead>
              {range(5).map((to) => (
                <TableCell key={to} className="px-1">
                  <Waiting className="h-8">
                    {from !== to + 1 && <Skeleton className="h-8 rounded-lg" />}
                  </Waiting>
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </SettingsPage>
  );
}

export function AutomationRuleSkeleton() {
  return (
    <SplitPage
      side={
        <Loading className="grid gap-4">
          <Skeleton className="h-20 w-full rounded-lg" />
          <Skeleton className="h-9 w-28 rounded-md" />
        </Loading>
      }
    >
      <Loading className="grid gap-5">
        <FieldSkeleton label={t("settings.automations.name")} />
        <Skeleton className="h-28 w-full rounded-lg" />
        <Skeleton className="h-11 w-full rounded-lg" />
        <Skeleton className="h-24 w-full rounded-lg" />
        <Skeleton className="h-11 w-full rounded-lg" />
      </Loading>
    </SplitPage>
  );
}

export function ProjectAutomationScreenSkeleton() {
  return (
    <SettingsPage raw back unplaced title={t("settings.page.automations")}>
      <AutomationRuleSkeleton />
    </SettingsPage>
  );
}

export function ProjectAutomationsScreenSkeleton() {
  const project = useKnownProject();
  const writes = !project || canWriteProject(project);
  return (
    <SettingsPage
      title={t("settings.page.automations")}
      description={writes ? undefined : t("settings.automations.readOnly")}
      actions={
        <Allowed when={writes}>
          <Button size="sm">
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.automations.add")}
          </Button>
        </Allowed>
      }
    >
      <RowsSkeleton two rows={3} icons={2} />
    </SettingsPage>
  );
}

export function ProjectFieldsScreenSkeleton() {
  const manages = useManagesProject();
  return (
    <SettingsPage
      title={t("settings.page.fields")}
      description={readOnly(manages)}
      actions={
        <Allowed when={manages}>
          <Button>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("settings.fields.add")}
          </Button>
        </Allowed>
      }
    >
      <RowsSkeleton handle={manages !== false} rows={4} icons={manages === false ? 0 : 2} />
    </SettingsPage>
  );
}

export function ProjectIssueTemplatesScreenSkeleton() {
  const project = useKnownProject();
  const writes = !project || canWriteProject(project);
  return (
    <SettingsPage title={t("settings.page.issueTemplates")}>
      <RowsSkeleton picture="size-4" icons={writes ? 1 : 0} />
    </SettingsPage>
  );
}

export function ProjectStandardsScreenSkeleton() {
  const manages = useManagesProject();
  const project = useKnownProject();
  return (
    <SettingsPage title={t("settings.page.standards")} description={readOnly(manages)}>
      <ChoiceFieldSkeleton
        label={t("standards.switch.project")}
        description={t("standards.switch.projectHint")}
      />
      <SwitchSkeleton label={t("standards.dates.label")} description={t("standards.dates.hint")} />
      <Section
        title={t("standards.list.title")}
        description={
          <>
            {t("standards.list.projectHint")}
            {project && !project.standards_enabled && ` ${offNote(project)}`}
          </>
        }
      >
        {project && <StandardsSkeleton picture="size-4" icons={manages ? 1 : 0} />}
      </Section>
    </SettingsPage>
  );
}

export function ProjectSprintsScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.sprints")} description={readOnly(useManagesProject())}>
      <SwitchSkeleton
        label={t("settings.sprints.enable")}
        description={t("settings.sprints.hint")}
      />
    </SettingsPage>
  );
}

/** Below the switch it is not known what comes first, see routes/project-releases.tsx. */
export function ProjectReleasesScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.releases")}
      description={readOnly(useManagesProject())}
      actions={
        <Button variant="outline">
          <Package aria-hidden="true" className="bar-icon" />
          {t("settings.releases.open")}
        </Button>
      }
    >
      <SwitchSkeleton
        label={t("settings.releases.auto")}
        description={t("settings.releases.autoHint")}
      />
      <TextSkeleton lines={8} />
    </SettingsPage>
  );
}

/** One connected repository, see routes/project-code.tsx. */
export const RepoSkeleton = () => (
  <Section title={<Line width={144} />}>
    <FactsSkeleton
      labels={[
        t("git.repo.lastLook"),
        t("git.repo.news"),
        t("git.repo.branch"),
        t("git.repo.build"),
      ]}
    />
  </Section>
);

export function ProjectCodeScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.code")} description={readOnly(useManagesProject())}>
      <RepoSkeleton />
    </SettingsPage>
  );
}

// The instance

export const OverviewSkeleton = () => (
  <FactsSkeleton
    labels={[...counts.map((key) => t(`settings.admin.${key}`)), t("settings.admin.files")]}
  />
);

export function AdminOverviewScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.overview")}>
      <OverviewSkeleton />
    </SettingsPage>
  );
}

export const UsersSkeleton = () => (
  <RowsSkeleton two rows={8} picture="size-5 rounded-full" icons={1} />
);

export function AdminUsersScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.users")}
      description={<AgentsHint />}
      actions={
        <Button>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.users.create")}
        </Button>
      }
    >
      <div className="grid grid-cols-1 gap-4">
        <SearchField label={t("settings.users.search")} value="" onChange={() => {}} />
        <UsersSkeleton />
      </div>
    </SettingsPage>
  );
}

export const WorkspacesSkeleton = () => <RowsSkeleton two rows={4} icons={2} />;

export function AdminWorkspacesScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.workspaces")} description={<AgentsHint />}>
      <WorkspacesSkeleton />
    </SettingsPage>
  );
}

/** Compare Entry. */
export function AuditSkeleton() {
  return (
    <Loading className={rowsClass}>
      {range(12).map((row) => (
        <div key={row} className={entryClass}>
          <span className={entryTimeClass}>
            <Line width={112} className="@max-xl:h-4" />
          </span>
          <span className={entryActorClass}>
            <Line width={88} className="@max-xl:h-4" />
          </span>
          <span className={entryTextClass}>
            <Line width={widthOf(row, 35, 70)} />
            <Line small width={widthOf(row + 2, 25, 55)} />
          </span>
        </div>
      ))}
    </Loading>
  );
}

export function AdminAuditScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.audit")}>
      <div className="grid grid-cols-1 gap-4">
        <div className="flex flex-wrap items-center gap-2">
          <ChoiceSkeleton className="w-56">{t("settings.audit.all")}</ChoiceSkeleton>
        </div>
        <AuditSkeleton />
      </div>
    </SettingsPage>
  );
}

export function SystemSkeleton() {
  return (
    <>
      <Waiting>
        <Line width={200} />
      </Waiting>
      <Section
        title={t("settings.system.instance")}
        description={
          <Waiting>
            <Line width={240} />
          </Waiting>
        }
      >
        <FactsSkeleton
          labels={[
            t("settings.system.version"),
            t("settings.system.goVersion"),
            t("settings.system.uptime"),
            t("settings.system.memory"),
            t("settings.system.connections"),
          ]}
        />
      </Section>
      <Section title={t("settings.system.database")}>
        <FactsSkeleton
          labels={[
            t("settings.system.state"),
            t("settings.system.engine"),
            t("settings.system.migrations"),
            t("settings.system.size"),
            t("settings.system.latency"),
          ]}
        />
      </Section>
      <Section title={t("settings.system.storage")}>
        <FactsSkeleton
          labels={[
            t("settings.system.files"),
            t("settings.system.writable"),
            t("settings.system.used"),
            t("settings.system.free"),
            t("settings.system.backup"),
          ]}
        />
      </Section>
    </>
  );
}

export function AdminSystemScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.system")}
      actions={
        <Button variant="outline">
          <RefreshCw aria-hidden="true" />
          {t("settings.refresh")}
        </Button>
      }
    >
      <SystemSkeleton />
    </SettingsPage>
  );
}

export function InstanceSkeleton() {
  const instance = useQuery({ ...instanceQuery, enabled: false }).data;
  const email = instance?.email ?? true;
  return (
    <div className="grid gap-4">
      <FieldGroup>
        <FieldSkeleton
          label={t("settings.instance.name")}
          description={t("settings.instance.nameHint")}
        />
        <CheckSkeleton label={t("settings.instance.openSignUp")} />
        <CheckSkeleton
          label={t("settings.instance.verify")}
          description={email ? undefined : t("settings.notifications.noEmail")}
        />
        <ChoiceFieldSkeleton label={t("settings.instance.creation")} />
        <CheckSkeleton
          label={t("settings.instance.versionCheck")}
          description={t("settings.instance.versionCheckHint")}
        />
        <ChoiceFieldSkeleton
          label={t("settings.instance.reportsProject")}
          description={t("settings.instance.reportsProjectHint")}
        />
      </FieldGroup>
      <div>
        <Button inert>{t("settings.instance.save")}</Button>
      </div>
    </div>
  );
}

export function AdminSettingsScreenSkeleton() {
  return (
    <SettingsPage title={t("settings.page.settings")}>
      <InstanceSkeleton />
    </SettingsPage>
  );
}

export const WebhooksSkeleton = () => <RowsSkeleton two rows={4} icons={1} />;

export function AdminWebhooksScreenSkeleton() {
  return (
    <SettingsPage
      title={t("settings.page.webhooks")}
      actions={
        <Button>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.webhooks.create")}
        </Button>
      }
    >
      <WebhooksSkeleton />
    </SettingsPage>
  );
}
