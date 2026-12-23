import { Plus, Tag } from "lucide-react";
import { useState } from "react";
import { useCreateLabel, useDeleteLabel, useLabels, useUpdateLabel } from "@/api/labels";
import { useWorkspaceAccess } from "@/api/members";
import type { Color, Label } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { LabelBadge } from "@/components/label-badge";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { ColorField } from "../components/color-field";
import { Form, Modal } from "../components/form";
import { EditDelete, Loaded, Rows } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { LabelsSkeleton } from "../skeletons";

export default function WorkspaceLabelsRoute() {
  const workspace = useWorkspace();
  const labels = useLabels(workspace.id);
  const remove = useDeleteLabel(workspace.id);
  const [editing, setEditing] = useState<Label | "new" | null>(null);
  const [removing, setRemoving] = useState<Label | null>(null);
  const { manage, writeShared: canEdit } = useWorkspaceAccess(workspace);
  const create = canEdit && (
    <Button onClick={() => setEditing("new")}>
      <Plus aria-hidden="true" className="bar-icon" />
      {t("settings.labels.create")}
    </Button>
  );

  return (
    <SettingsPage title={t("settings.page.labels")} actions={create}>
      <Loaded query={labels} skeleton={<LabelsSkeleton />}>
        {(data) => (
          <Rows
            items={data}
            rowKey={(label) => label.id}
            empty={{
              icon: Tag,
              title: t("settings.labels.empty"),
              description: t("settings.labels.emptyHint"),
              action: canEdit && (
                <Button variant="outline" onClick={() => setEditing("new")}>
                  {t("settings.labels.create")}
                </Button>
              ),
            }}
          >
            {(label) => (
              <>
                <div className="min-w-0 flex-1">
                  <LabelBadge label={label} />
                </div>
                <EditDelete
                  name={label.name}
                  onEdit={canEdit ? () => setEditing(label) : undefined}
                  onDelete={manage ? () => setRemoving(label) : undefined}
                />
              </>
            )}
          </Rows>
        )}
      </Loaded>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.labels.create") : t("common.edit")}
      >
        {editing && (
          <LabelForm label={editing === "new" ? null : editing} onDone={() => setEditing(null)} />
        )}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
        description={t("settings.labels.deleteHint")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function LabelForm({ label, onDone }: { label: Label | null; onDone: () => void }) {
  const workspace = useWorkspace();
  const create = useCreateLabel(workspace.id);
  const update = useUpdateLabel(workspace.id);
  const [name, setName] = useState(label?.name ?? "");
  const [color, setColor] = useState<Color>(label?.color ?? "gray");
  return (
    <Form
      onSubmit={async () => {
        if (label) await update.mutateAsync({ id: label.id, name, color });
        else await create.mutateAsync({ name, color });
        onDone();
      }}
      submitLabel={label ? t("settings.labels.save") : t("settings.labels.create")}
      pending={create.isPending || update.isPending}
      error={create.error ?? update.error}
    >
      <TextField
        label={t("settings.name")}
        required
        maxLength={80}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
      <ColorField value={color} onChange={setColor} />
    </Form>
  );
}
