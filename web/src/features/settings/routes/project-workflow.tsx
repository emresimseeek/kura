import { Hand } from "lucide-react";
import { useState } from "react";
import {
  useDeleteIssueType,
  useDeleteStatus,
  useSaveIssueType,
  useSaveStatus,
} from "@/api/projects";
import type { Color, IssueType, IssueTypeLevel, Status, StatusCategory } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IssueTypeIcon, issueTypeIcons, StatusIcon } from "@/components/issue-icons";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { ColorField } from "../components/color-field";
import { CheckRow, Form, Modal, SelectField } from "../components/form";
import { IconField } from "../components/icon-field";

import { SortableRows } from "../components/sortable";
import { FinishedIssues } from "../project/finished-issues";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

const categories: StatusCategory[] = ["backlog", "todo", "in_progress", "done"];
const levels: IssueTypeLevel[] = ["epic", "standard", "subtask"];

export default function ProjectWorkflowRoute() {
  const { notice } = useManage();
  return (
    <SettingsPage title={t("settings.page.workflow")} description={notice}>
      <Statuses />
      <Types />
      <FinishedIssues />
    </SettingsPage>
  );
}

function Statuses() {
  const project = useProject();
  const { manage } = useManage();
  const save = useSaveStatus(project.id);
  const remove = useDeleteStatus(project.id);
  const [editing, setEditing] = useState<Status | "new" | null>(null);
  const [removing, setRemoving] = useState<Status | null>(null);
  const others = project.statuses.filter((status) => status.id !== removing?.id);

  return (
    <Section
      title={t("settings.workflow.statuses")}
      actions={
        manage && (
          <Button variant="outline" size="sm" onClick={() => setEditing("new")}>
            {t("settings.workflow.addStatus")}
          </Button>
        )
      }
    >
      <SortableRows
        items={project.statuses}
        disabled={!manage}
        onMove={(id, after_id) => save.mutateAsync({ id, after_id })}
        onEdit={setEditing}
        onDelete={setRemoving}
      >
        {(status) => (
          <>
            <StatusIcon status={status} decorative />
            <span className="truncate">{status.name}</span>
            <span className="ml-auto inline-flex shrink-0 items-center text-muted-foreground text-xs">
              {status.waits_for_person && (
                <>
                  <span className="whitespace-pre @max-xl:sr-only">
                    {`${t("settings.workflow.waits")} · `}
                  </span>
                  <Hand aria-hidden="true" className="mr-1.5 size-3.5 @xl:hidden" />
                </>
              )}
              {t(`common.category.${status.category}`)}
            </span>
          </>
        )}
      </SortableRows>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.workflow.addStatus") : (editing?.name ?? "")}
      >
        {editing && (
          <StatusForm status={editing === "new" ? null : editing} onDone={() => setEditing(null)} />
        )}
      </Modal>
      <Replace
        removing={removing}
        options={others}
        onClose={() => setRemoving(null)}
        onConfirm={(moveTo) => remove.mutateAsync({ id: removing?.id ?? "", moveTo })}
      />
    </Section>
  );
}

function StatusForm({ status, onDone }: { status: Status | null; onDone: () => void }) {
  const save = useSaveStatus(useProject().id);
  const [name, setName] = useState(status?.name ?? "");
  const [category, setCategory] = useState<StatusCategory>(status?.category ?? "todo");
  const [color, setColor] = useState<Color>((status?.color as Color) || "gray");
  const [waits, setWaits] = useState(status?.waits_for_person ?? false);
  const canWait = category !== "done";
  return (
    <Form
      onSubmit={async () => {
        const waits_for_person = waits && canWait;
        await save.mutateAsync({ id: status?.id, name, category, color, waits_for_person });
        onDone();
      }}
      submitLabel={t("settings.workflow.saveStatus")}
      pending={save.isPending}
      error={save.error}
      messages={{ done_unmet: t("settings.workflow.doneUnmet") }}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={40}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <SelectField
        label={t("settings.workflow.category")}
        value={category}
        options={categories.map((value) => ({ value, label: t(`common.category.${value}`) }))}
        onChange={(value) => setCategory(value as StatusCategory)}
      />
      <ColorField value={color} onChange={setColor} />
      <CheckRow
        label={t("settings.workflow.waits")}
        description={t("settings.workflow.waitsHint")}
        checked={waits && canWait}
        disabled={!canWait}
        onChange={setWaits}
      />
    </Form>
  );
}

function Types() {
  const project = useProject();
  const { manage } = useManage();
  const save = useSaveIssueType(project.id);
  const remove = useDeleteIssueType(project.id);
  const [editing, setEditing] = useState<IssueType | "new" | null>(null);
  const [removing, setRemoving] = useState<IssueType | null>(null);
  const others = project.types.filter((type) => type.id !== removing?.id);

  return (
    <Section
      title={t("settings.workflow.types")}
      actions={
        manage && (
          <Button variant="outline" size="sm" onClick={() => setEditing("new")}>
            {t("settings.workflow.addType")}
          </Button>
        )
      }
    >
      <SortableRows
        items={project.types}
        disabled={!manage}
        onMove={(id, after_id) => save.mutateAsync({ id, after_id })}
        onEdit={setEditing}
        onDelete={setRemoving}
      >
        {(type) => (
          <>
            <IssueTypeIcon type={type} decorative />
            <span className="truncate">{type.name}</span>
            <span className="ml-auto text-muted-foreground text-xs">
              {t(`settings.workflow.level.${type.level}`)}
            </span>
          </>
        )}
      </SortableRows>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.workflow.addType") : (editing?.name ?? "")}
      >
        {editing && (
          <TypeForm type={editing === "new" ? null : editing} onDone={() => setEditing(null)} />
        )}
      </Modal>
      <Replace
        removing={removing}
        options={others}
        onClose={() => setRemoving(null)}
        onConfirm={(moveTo) => remove.mutateAsync({ id: removing?.id ?? "", moveTo })}
      />
    </Section>
  );
}

function TypeForm({ type, onDone }: { type: IssueType | null; onDone: () => void }) {
  const save = useSaveIssueType(useProject().id);
  const [name, setName] = useState(type?.name ?? "");
  const [level, setLevel] = useState<IssueTypeLevel>(type?.level ?? "standard");
  const [icon, setIcon] = useState(type?.icon ?? "");
  return (
    <Form
      onSubmit={async () => {
        await save.mutateAsync({ id: type?.id, name, level, icon });
        onDone();
      }}
      submitLabel={t("settings.workflow.saveType")}
      pending={save.isPending}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={40}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <SelectField
        label={t("settings.workflow.level")}
        value={level}
        options={levels.map((value) => ({ value, label: t(`settings.workflow.level.${value}`) }))}
        onChange={(value) => setLevel(value as IssueTypeLevel)}
      />
      <IconField value={icon} onChange={setIcon} icons={issueTypeIcons} />
    </Form>
  );
}

/** Deleting a status or type, with the one that takes over its issues. */
function Replace({
  removing,
  options,
  onClose,
  onConfirm,
}: {
  removing: { id: string; name: string } | null;
  options: { id: string; name: string }[];
  onClose: () => void;
  onConfirm: (moveTo: string | undefined) => Promise<unknown>;
}) {
  const [chosen, setChosen] = useState("");
  const moveTo = options.find((item) => item.id === chosen)?.id ?? options[0]?.id;
  return (
    <ConfirmDialog
      open={removing !== null}
      onOpenChange={onClose}
      title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
      description={t("settings.workflow.deleteHint")}
      confirmLabel={t("common.delete")}
      onConfirm={() => onConfirm(moveTo)}
      messages={{ done_unmet: t("settings.workflow.doneUnmet") }}
    >
      <SelectField
        label={t("settings.workflow.moveTo")}
        value={moveTo ?? ""}
        onChange={setChosen}
        options={options.map((item) => ({ value: item.id, label: item.name }))}
      />
    </ConfirmDialog>
  );
}
