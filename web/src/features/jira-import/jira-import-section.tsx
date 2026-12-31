import { Link } from "@tanstack/react-router";
import { ArrowRight } from "lucide-react";
import { useImports } from "@/api/imports";
import { useWorkspaceAccess } from "@/api/members";
import type { Workspace } from "@/api/types";
import { Actions, Section } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Row, RowText, rowsClass } from "@/features/settings/components/layout";
import { t } from "@/i18n";
import { primaryCountSummary, stateBadgeClass, stateBadgeVariant, stateLabel } from "./format";

/** Entry point to the Jira importer, shown right beside existing import options. */
export function JiraImportSection({ workspace }: { workspace: Workspace }) {
  const { writeShared } = useWorkspaceAccess(workspace);
  const runs = useImports(workspace.id, writeShared);
  if (!writeShared) return null;
  const recent = (runs.data ?? []).slice(0, 5);
  return (
    <Section title={t("imports.jira.section")} description={t("imports.jira.sectionHint")}>
      <Button variant="outline" asChild>
        <Link to="/settings/w/$slug/transfer/jira" params={{ slug: workspace.slug }}>
          <ArrowRight aria-hidden="true" />
          {t("imports.jira.open")}
        </Link>
      </Button>
      {recent.length > 0 && (
        <ul className={rowsClass}>
          {recent.map((run) => {
            const label = run.target_key ? `${run.source_key} → ${run.target_key}` : run.source_key;
            const summary = primaryCountSummary(run);
            return (
              <Row key={run.id}>
                <RowText
                  title={run.source_name ? `${label} · ${run.source_name}` : label}
                  meta={[t(`imports.jira.mode.${run.mode}`), summary].filter(Boolean).join(" · ")}
                />
                <Badge
                  variant={stateBadgeVariant(run.state)}
                  className={stateBadgeClass(run.state)}
                >
                  {stateLabel(run.state)}
                </Badge>
                <Actions>
                  <Button variant="outline" size="sm" asChild>
                    <Link
                      to="/settings/w/$slug/transfer/jira"
                      params={{ slug: workspace.slug }}
                      search={{ import: run.id }}
                    >
                      {t("imports.jira.openRun")}
                    </Link>
                  </Button>
                </Actions>
              </Row>
            );
          })}
        </ul>
      )}
    </Section>
  );
}
