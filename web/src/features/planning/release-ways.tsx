import { Link } from "@tanstack/react-router";
import { Bot, GitBranch, type LucideIcon, Plus, RefreshCw } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { useReleases } from "@/api/planning";
import { useUpdateProject } from "@/api/projects";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { ReleaseCiDialog } from "./release-ci-dialog";
import { nextRelease } from "./release-data";

/** Says how issues get into a release, with what is needed for each way at hand. */
export function ReleaseWays({
  inside,
  wide,
}: {
  /** On the page of one release, not on the list. */
  inside?: boolean;
  /** Beside each other where there is room. */
  wide?: boolean;
}) {
  const workspace = useWorkspace();
  const project = useProject();
  const releases = useReleases(project.id).data;
  const update = useUpdateProject(project.id);
  const [showsCi, setShowsCi] = useState(false);
  const autoId = useId();
  const next = nextRelease(releases);
  const auto = project.release_auto;
  const manage = project.access === "manage" && !project.archived_at;

  return (
    <Section title={t(inside ? "planning.release.waysHere" : "planning.release.ways")}>
      <ul
        className={cn(
          "grid grid-cols-1 gap-x-8 gap-y-4",
          wide && "@xl:grid-cols-2 @5xl:grid-cols-4",
        )}
      >
        <Way icon={Plus} title={t("planning.release.wayHand")}>
          <p>{t("planning.release.wayHandText")}</p>
        </Way>
        <Way
          icon={RefreshCw}
          title={
            manage ? (
              <label htmlFor={autoId}>{t("planning.release.wayAuto")}</label>
            ) : (
              t("planning.release.wayAuto")
            )
          }
          end={
            manage && (
              <Switch
                id={autoId}
                checked={auto}
                disabled={update.isPending}
                aria-describedby={`${autoId}-hint`}
                onCheckedChange={(release_auto) => update.mutate({ release_auto })}
              />
            )
          }
        >
          <p id={`${autoId}-hint`}>
            {t("planning.release.wayAutoText")}{" "}
            {auto
              ? next
                ? t("planning.release.wayAutoNext", { name: next.name })
                : releases && t("planning.release.wayAutoNone")
              : !manage && t("planning.release.wayAutoOff")}
          </p>
        </Way>
        <Way icon={GitBranch} title={t("planning.release.wayCi")}>
          <p>{t("planning.release.wayCiText")}</p>
          <Button variant="link" edge="start" size="sm" onClick={() => setShowsCi(true)}>
            {t("planning.release.wayCiShow")}
          </Button>
        </Way>
        <Way icon={Bot} title={t("planning.release.wayAgent")}>
          <p>{t("planning.release.wayAgentText", { name: next?.name ?? "v1.4.0" })}</p>
          <Button variant="link" edge="start" size="sm" asChild>
            <Link to="/settings/w/$slug/agents" params={{ slug: workspace.slug }}>
              {t("planning.release.wayAgentLink")}
            </Link>
          </Button>
        </Way>
      </ul>
      {showsCi && <ReleaseCiDialog onClose={() => setShowsCi(false)} />}
    </Section>
  );
}

function Way({
  icon: Icon,
  title,
  end,
  children,
}: {
  icon: LucideIcon;
  title: ReactNode;
  end?: ReactNode;
  children: ReactNode;
}) {
  return (
    <li className="flex min-w-0 items-start gap-2">
      <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
      <div data-edges="" className="min-w-0 flex-1 text-muted-foreground">
        <div className="flex min-h-5 items-center justify-between gap-2 text-foreground">
          <span className="min-w-0">{title}</span>
          {end}
        </div>
        {children}
      </div>
    </li>
  );
}
