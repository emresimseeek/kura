import { Plus } from "lucide-react";
import { useState } from "react";
import { useWorkspaceAccess } from "@/api/members";
import { useProjects } from "@/api/projects";
import {
  useDeleteWorkspaceStandard,
  useSaveWorkspaceStandard,
  useSwitchWorkspaceStandards,
  useWorkspaceIncomplete,
  useWorkspaceStandards,
} from "@/api/standards";
import type { WorkspaceStandard } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { DialogBody } from "@/components/ui/dialog";
import { useProjectDetails } from "@/features/issues/lookup";
import { useWorkspace } from "@/features/shell";
import { noStandard, sectionKey } from "@/features/standards";
import { t } from "@/i18n";
import { Modal, SwitchRow } from "../components/form";
import { EditDelete, Loaded, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { StandardsSkeleton } from "../skeletons";
import { WorkspaceDatesSwitch } from "../standards/dates-switch";
import { offNote } from "../standards/off-note";
import { StandardForm } from "../standards/standard-form";
import { PreviewButton, standardSummary, TemplatesHint } from "../standards/summary";
import { TurnOnDialog } from "../standards/turn-on-dialog";

export default function WorkspaceStandardsRoute() {
  const workspace = useWorkspace();
  const { manage } = useWorkspaceAccess(workspace);
  const standards = useWorkspaceStandards(workspace.id);
  const change = useSwitchWorkspaceStandards(workspace.id);
  const remove = useDeleteWorkspaceStandard();
  const [asking, setAsking] = useState(false);
  const incomplete = useWorkspaceIncomplete(workspace.id, asking);
  const [open, setOpen] = useState<WorkspaceStandard | "new" | null>(null);
  const [removing, setRemoving] = useState<WorkspaceStandard | null>(null);
  const add = manage && (
    <Button onClick={() => setOpen("new")}>
      <Plus aria-hidden="true" className="bar-icon" />
      {t("standards.list.add")}
    </Button>
  );

  return (
    <SettingsPage
      title={t("settings.page.standards")}
      howTo="workspaceStandards"
      description={manage ? undefined : t("settings.readOnly")}
      actions={add}
    >
      <div className="grid gap-2">
        <SwitchRow
          label={t("standards.switch.workspace")}
          description={t("standards.switch.workspaceHint")}
          checked={workspace.standards_enabled}
          disabled={!manage || change.isPending}
          onChange={(on) => (on ? setAsking(true) : change.mutate(false))}
        />
        {!asking && <FormError error={change.error} />}
      </div>
      <WorkspaceDatesSwitch manage={manage} />
      <Section
        title={t("standards.list.title")}
        description={
          <>
            {t("standards.list.workspaceHint")}
            {!workspace.standards_enabled && ` ${offNote(workspace)}`}
          </>
        }
      >
        <Loaded query={standards} skeleton={<StandardsSkeleton icons={2} />}>
          {(data) => (
            <Rows
              items={data}
              rowKey={(standard) => standard.id}
              empty={{
                title: t("standards.list.empty"),
                description: t("standards.list.emptyHint"),
              }}
            >
              {(standard) => (
                <>
                  <RowText title={standard.type_name} meta={standardSummary(standard)} />
                  {manage ? (
                    <EditDelete
                      name={standard.type_name}
                      onEdit={() => setOpen(standard)}
                      onDelete={() => setRemoving(standard)}
                    />
                  ) : (
                    <PreviewButton name={standard.type_name} onClick={() => setOpen(standard)} />
                  )}
                </>
              )}
            </Rows>
          )}
        </Loaded>
      </Section>
      {standards.data && <TemplatesHint />}
      <TurnOnDialog
        open={asking}
        onClose={() => setAsking(false)}
        incomplete={incomplete}
        onConfirm={() => change.mutateAsync(true)}
      />
      <Modal
        open={open !== null}
        onOpenChange={() => setOpen(null)}
        className="sm:max-w-2xl"
        title={
          open === "new"
            ? t("standards.list.add")
            : t("standards.form.title", { name: open?.type_name ?? "" })
        }
        description={t("standards.form.description")}
      >
        {open && manage && (
          <EditStandard
            standard={open === "new" ? undefined : open}
            others={standards.data ?? []}
            onDone={() => setOpen(null)}
          />
        )}
        {open && open !== "new" && !manage && (
          <DialogBody>
            <Markdown value={open.body} workspaceId={workspace.id} />
          </DialogBody>
        )}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("standards.delete.title", { name: removing?.type_name ?? "" })}
        description={t("standards.delete.hint")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function EditStandard({
  standard,
  others,
  onDone,
}: {
  standard: WorkspaceStandard | undefined;
  others: WorkspaceStandard[];
  onDone: () => void;
}) {
  const workspace = useWorkspace();
  const save = useSaveWorkspaceStandard(workspace.id);
  // Types and fields belong to projects. Here they are known by their names.
  const projects = useProjectDetails(
    (useProjects(workspace.id).data ?? []).map((project) => project.id),
  );
  const taken = new Set(others.map((item) => sectionKey(item.type_name)));
  const types = byName(projects.flatMap((project) => project.types.map((type) => type.name)));
  const fields = byName(projects.flatMap((project) => project.fields.map((field) => field.name)));

  return (
    <StandardForm
      draftName={`standard.${standard?.id ?? workspace.id}`}
      standard={standard ?? noStandard}
      typeName={{
        value: standard?.type_name ?? "",
        known: types.filter((name) => !taken.has(sectionKey(name))),
      }}
      customFields={fields.map((name) => ({ value: `field:${name}` as const, label: name }))}
      save={save}
      onSave={(input, onSuccess) => save.mutate({ id: standard?.id, ...input }, { onSuccess })}
      onDone={onDone}
    />
  );
}

/** Names that differ only in case or accents are the same one. */
function byName(names: string[]): string[] {
  const found = new Map(names.toReversed().map((name) => [sectionKey(name), name]));
  return [...found.values()].sort((a, b) => a.localeCompare(b));
}
