import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useState } from "react";
import { projectReposQuery } from "@/api/git";
import { useWorkspaceAccess } from "@/api/members";
import {
  useDeleteProjectStandard,
  useProjectIncomplete,
  useProjectStandards,
  useSaveProjectStandard,
  useSwitchProjectStandards,
  useWorkspaceStandards,
} from "@/api/standards";
import type { IssueType, ProjectStandard, ProjectStandardsSetting } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Markdown } from "@/components/editor";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { IssueTypeIcon } from "@/components/issue-icons";
import { Actions, Section } from "@/components/layout";
import { DialogBody } from "@/components/ui/dialog";
import { useProject, useWorkspace } from "@/features/shell";
import { noStandard, sectionKey } from "@/features/standards";
import { t } from "@/i18n";
import { Modal, SelectField } from "../components/form";
import { EditDelete, Loaded, Rows, RowText } from "../components/layout";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { StandardsSkeleton } from "../skeletons";
import { DatesSwitch } from "../standards/dates-switch";
import { offNote } from "../standards/off-note";
import { StandardForm } from "../standards/standard-form";
import { PreviewButton, standardSummary, TemplatesHint } from "../standards/summary";
import { TurnOnDialog } from "../standards/turn-on-dialog";

interface TypeStandard {
  type: IssueType;
  standard: ProjectStandard;
}

export default function ProjectStandardsRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage, notice } = useManage();
  const repos = useQuery({ ...projectReposQuery(project.id), enabled: manage });
  const saved = useProjectStandards(project.id);
  // The form has a rule only for projects with a repository, so nobody opens it before that is known.
  const standards = { ...saved, data: manage && repos.isPending ? undefined : saved.data };
  const change = useSwitchProjectStandards(project.id);
  /** The setting that would turn standards on, while the person is asked. */
  const [asking, setAsking] = useState<ProjectStandardsSetting | null>(null);
  const incomplete = useProjectIncomplete(project.id, asking !== null);
  const [open, setOpen] = useState<TypeStandard | null>(null);
  const [removing, setRemoving] = useState<TypeStandard | null>(null);
  const remove = useDeleteProjectStandard(project.id);

  const choose = (next: ProjectStandardsSetting) => {
    const on = next === "on" || (next === "inherit" && workspace.standards_enabled);
    if (on && !project.standards_enabled) setAsking(next);
    else change.mutate(next);
  };

  return (
    <SettingsPage
      title={t("settings.page.standards")}
      howTo="projectStandards"
      description={notice}
    >
      <div className="grid gap-2">
        <SelectField
          label={t("standards.switch.project")}
          description={t("standards.switch.projectHint")}
          value={project.standards}
          disabled={!manage || change.isPending}
          onChange={(value) => choose(value as ProjectStandardsSetting)}
          options={[
            {
              value: "inherit",
              label: t(
                workspace.standards_enabled
                  ? "standards.switch.inheritOn"
                  : "standards.switch.inheritOff",
              ),
            },
            { value: "on", label: t("standards.switch.on") },
            { value: "off", label: t("standards.switch.off") },
          ]}
        />
        {!asking && <FormError error={change.error} />}
      </div>
      <DatesSwitch standards={standards.data} manage={manage} />
      <Section
        title={t("standards.list.title")}
        description={
          <>
            {t("standards.list.projectHint")}
            {!project.standards_enabled && ` ${offNote(project)}`}
          </>
        }
      >
        <Loaded query={standards} skeleton={<StandardsSkeleton picture="size-4" icons={1} />}>
          {(data) => (
            <Rows
              items={project.types.map((type) => ({
                type,
                standard: data.find((item) => item.type_id === type.id) ?? {
                  ...noStandard,
                  type_id: type.id,
                  source: null,
                  dates_from: null,
                },
              }))}
              rowKey={(item) => item.type.id}
              empty={{ title: t("standards.list.empty") }}
            >
              {(item) => (
                <TypeRow
                  item={item}
                  manage={manage}
                  onOpen={() => setOpen(item)}
                  onRemove={() => setRemoving(item)}
                />
              )}
            </Rows>
          )}
        </Loaded>
      </Section>
      {standards.data && <TemplatesHint />}
      <TurnOnDialog
        open={asking !== null}
        onClose={() => setAsking(null)}
        incomplete={incomplete}
        onConfirm={() => (asking ? change.mutateAsync(asking) : Promise.resolve())}
      />
      <Modal
        open={open !== null}
        onOpenChange={() => setOpen(null)}
        className="sm:max-w-2xl"
        title={t(
          manage && open?.standard.source === "workspace"
            ? "standards.source.replace"
            : "standards.form.title",
          { name: open?.type.name ?? "" },
        )}
        description={t("standards.form.description")}
      >
        {open && manage && (
          <EditStandard
            item={open}
            hasRepository={repos.data && repos.data.length > 0}
            onDone={() => setOpen(null)}
          />
        )}
        {open && !manage && (
          <DialogBody>
            <Markdown value={open.standard.body} workspaceId={workspace.id} />
          </DialogBody>
        )}
      </Modal>
      <RemoveDialog
        item={removing}
        onClose={() => setRemoving(null)}
        onConfirm={() => remove.mutateAsync(removing?.type.id ?? "")}
      />
    </SettingsPage>
  );
}

function TypeRow({
  item: { type, standard },
  manage,
  onOpen,
  onRemove,
}: {
  item: TypeStandard;
  manage: boolean;
  onOpen: () => void;
  onRemove: () => void;
}) {
  const { fields } = useProject();
  const source = t(`standards.source.${standard.source ?? "none"}`);
  return (
    <>
      <IssueTypeIcon type={type} decorative />
      <RowText
        title={type.name}
        meta={standard.source ? `${source} · ${standardSummary(standard, fields)}` : source}
      />
      {manage && standard.source === "project" && (
        <EditDelete name={type.name} onEdit={onOpen} onDelete={onRemove} />
      )}
      {manage && standard.source !== "project" && (
        <Actions className="text-muted-foreground">
          <IconButton label={t("standards.source.replace", { name: type.name })} onClick={onOpen}>
            <Plus aria-hidden="true" />
          </IconButton>
        </Actions>
      )}
      {!manage && standard.body && <PreviewButton name={type.name} onClick={onOpen} />}
    </>
  );
}

function EditStandard({
  item,
  hasRepository,
  onDone,
}: {
  item: TypeStandard;
  hasRepository: boolean | undefined;
  onDone: () => void;
}) {
  const project = useProject();
  const save = useSaveProjectStandard(project.id);
  return (
    <StandardForm
      draftName={`standard.${project.id}.${item.type.id}`}
      standard={item.standard}
      customFields={project.fields.map((field) => ({
        value: `field:${field.id}` as const,
        label: field.name,
      }))}
      hasRepository={hasRepository}
      save={save}
      onSave={(input, onSuccess) => save.mutate({ typeId: item.type.id, ...input }, { onSuccess })}
      onDone={onDone}
    />
  );
}

/** Without a standard of its own the project uses the one of the workspace, if there is one. */
function RemoveDialog({
  item,
  onClose,
  onConfirm,
}: {
  item: TypeStandard | null;
  onClose: () => void;
  onConfirm: () => Promise<unknown>;
}) {
  const workspace = useWorkspace();
  const name = item?.type.name ?? "";
  // People who are limited to some projects cannot read the standards of the workspace.
  const { limited } = useWorkspaceAccess(workspace);
  const shared = useWorkspaceStandards(limited === false ? workspace.id : undefined).data;
  const falls = shared?.some((other) => sectionKey(other.type_name) === sectionKey(name)) ?? true;
  return (
    <ConfirmDialog
      open={item !== null}
      onOpenChange={onClose}
      title={t(falls ? "standards.source.followTitle" : "standards.delete.title", { name })}
      description={t(falls ? "standards.source.followHint" : "standards.delete.hint")}
      confirmLabel={t(falls ? "standards.source.follow" : "common.delete")}
      onConfirm={onConfirm}
    />
  );
}
