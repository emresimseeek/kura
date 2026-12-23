import { Plus, TextCursorInput } from "lucide-react";
import { useState } from "react";
import { useDeleteField, useSaveField } from "@/api/projects";
import type { CustomField } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { Modal } from "../components/form";
import { SortableRows } from "../components/sortable";
import { FieldForm } from "../project/field-form";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

export default function ProjectFieldsRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const save = useSaveField(project.id);
  const remove = useDeleteField(project.id);
  const [editing, setEditing] = useState<CustomField | "new" | null>(null);
  const [removing, setRemoving] = useState<CustomField | null>(null);
  const add = manage && (
    <Button onClick={() => setEditing("new")}>
      <Plus aria-hidden="true" className="bar-icon" />
      {t("settings.fields.add")}
    </Button>
  );

  return (
    <SettingsPage title={t("settings.page.fields")} description={notice} actions={add}>
      {project.fields.length === 0 ? (
        <EmptyState
          icon={TextCursorInput}
          title={t("settings.fields.empty")}
          description={t("settings.fields.emptyHint")}
          action={
            manage && (
              <Button variant="outline" onClick={() => setEditing("new")}>
                {t("settings.fields.add")}
              </Button>
            )
          }
        />
      ) : (
        <SortableRows
          items={project.fields}
          disabled={!manage}
          onMove={(id, after_id) => save.mutateAsync({ id, after_id })}
          onEdit={setEditing}
          onDelete={setRemoving}
        >
          {(field) => (
            <>
              <span className="truncate">{field.name}</span>
              <span className="ml-auto text-muted-foreground text-xs">
                {t(`settings.fields.type.${field.type}`)}
                {field.required && ` · ${t("settings.fields.required")}`}
              </span>
            </>
          )}
        </SortableRows>
      )}
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.fields.add") : (editing?.name ?? "")}
      >
        {editing && (
          <FieldForm field={editing === "new" ? null : editing} onDone={() => setEditing(null)} />
        )}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
        description={t("settings.fields.deleteHint")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}
