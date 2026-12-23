import { FileText, Pencil, Plus, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useState } from "react";
import { useDraftUpload } from "@/api/issue-extras";
import { limits } from "@/api/limits";
import { useProjects } from "@/api/projects";
import type { Template } from "@/api/types";
import { useTemplateChanges, useTemplates } from "@/api/wiki";
import { canManageWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { SortableList } from "@/components/sortable-list";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { TopBarActions, useWorkspace } from "@/features/shell";
import { BodyField, RequiredSections, requiredKeys, requiredSections } from "@/features/standards";
import { useDraft } from "@/hooks/use-draft";
import { t } from "@/i18n";
import { IconPicker, PageIcon } from "./page-icon";

interface TemplateManagerProps {
  workspaceId: string;
  /** Whether the caller may change the templates of the whole workspace. */
  writeShared: boolean;
  /** Leave it out for the templates of the whole workspace. */
  projectId?: string;
  /** What stands in the place of the list while it loads. */
  skeleton: ReactNode;
}

/** Lists, creates, edits and deletes page templates. */
export function TemplateManager({
  workspaceId,
  writeShared,
  projectId,
  skeleton,
}: TemplateManagerProps) {
  const workspace = useWorkspace();
  const templates = useTemplates(workspaceId);
  const project = useProjects(workspaceId, { archived: true }).data?.find(
    (item) => item.id === projectId,
  );
  const canWrite = projectId
    ? project !== undefined && project.access !== "read" && project.archived_at === null
    : writeShared;
  // A template with required sections is a standard, which only people who manage it can change.
  const canManage = projectId ? project?.access === "manage" : canManageWorkspace(workspace);
  const canChange = (template: Template) =>
    canWrite && (canManage || !template.sections.some((section) => section.required));
  const { move, remove } = useTemplateChanges(workspaceId);
  const [editing, setEditing] = useState<Template | "new" | null>(null);
  const [removing, setRemoving] = useState<Template | null>(null);
  const own = templates.data?.filter((item) => item.project_id === (projectId ?? null));

  if (templates.isPending) return skeleton;
  if (templates.isError) {
    return <ErrorState error={templates.error} onRetry={() => void templates.refetch()} />;
  }
  return (
    <div className="grid grid-cols-1 gap-2">
      {canWrite && (
        <TopBarActions>
          <Button onClick={() => setEditing("new")}>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("wiki.templates.create")}
          </Button>
        </TopBarActions>
      )}
      {own?.length === 0 ? (
        <EmptyState
          icon={FileText}
          title={t("wiki.templates.empty")}
          description={t("wiki.templates.emptyDescription")}
          action={
            canWrite ? (
              <Button variant="outline" onClick={() => setEditing("new")}>
                {t("wiki.templates.create")}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <SortableList
          items={own ?? []}
          disabled={!canWrite || (own?.length ?? 0) < 2}
          onMove={(id, afterId) => move.mutateAsync({ id, afterId })}
          className="divide-y border-b"
          rowClassName="flex min-h-9 items-center gap-2 py-1"
        >
          {(template, handle) => (
            <>
              {handle}
              <PageIcon icon={template.icon} />
              <TemplateName template={template} fixed={canWrite && !canChange(template)} />
              {canChange(template) && (
                <Actions className="text-muted-foreground">
                  <IconButton
                    label={t("settings.editItem", { name: template.name })}
                    onClick={() => setEditing(template)}
                  >
                    <Pencil aria-hidden="true" />
                  </IconButton>
                  <IconButton
                    label={t("settings.deleteItem", { name: template.name })}
                    onClick={() => setRemoving(template)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </Actions>
              )}
            </>
          )}
        </SortableList>
      )}
      <Dialog open={editing !== null} onOpenChange={(open) => !open && setEditing(null)}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>
              {t(editing === "new" ? "wiki.templates.create" : "wiki.templates.edit")}
            </DialogTitle>
            <DialogDescription>{t("wiki.templates.formDescription")}</DialogDescription>
          </DialogHeader>
          {editing !== null && (
            <TemplateForm
              workspaceId={workspaceId}
              projectId={projectId}
              canManage={canManage}
              template={editing === "new" ? undefined : editing}
              onDone={() => setEditing(null)}
            />
          )}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("wiki.templates.removeTitle", { name: removing?.name ?? "" })}
        description={t("wiki.templates.removeDescription")}
        confirmLabel={t("common.delete")}
        onConfirm={() => removing && remove.mutateAsync(removing.id)}
      />
    </div>
  );
}

function TemplateName({ template, fixed }: { template: Template; fixed: boolean }) {
  const count = template.sections.filter((section) => section.required).length;
  return (
    <div className="min-w-0 flex-1 py-1">
      <div className="truncate">{template.name}</div>
      {count > 0 && (
        <div className="text-muted-foreground text-xs tabular-nums">
          {t("standards.list.sections", { count })}
          {fixed && `. ${t("standards.form.manage")}`}
        </div>
      )}
    </div>
  );
}

interface TemplateFormProps extends Omit<TemplateManagerProps, "writeShared" | "skeleton"> {
  /** Whether the caller may require sections. */
  canManage: boolean;
  template?: Template;
  onDone: () => void;
}

function TemplateForm({ workspaceId, projectId, canManage, template, onDone }: TemplateFormProps) {
  const { save } = useTemplateChanges(workspaceId);
  const [name, setName] = useState(template?.name ?? "");
  const [icon, setIcon] = useState(template?.icon ?? "");
  // The long part survives closing the dialog.
  const [draft, setDraft] = useDraft<string>(
    `template.${template?.id ?? projectId ?? workspaceId}`,
  );
  const body = draft ?? template?.body ?? "";
  const [required, setRequired] = useState(() => requiredKeys(template?.sections));
  const { upload } = useDraftUpload(workspaceId);

  const discard = () => {
    setDraft(null);
    onDone();
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    save.mutate(
      {
        id: template?.id,
        name: name.trim(),
        icon,
        body,
        ...(canManage && { sections: requiredSections(body, required) }),
        project_id: projectId,
      },
      { onSuccess: discard },
    );
  };

  return (
    <form onSubmit={submit} className="contents">
      <DialogBody>
        <div className="flex items-end gap-2 *:first:pull-start">
          <IconPicker value={icon} onChange={setIcon} />
          <div className="min-w-0 flex-1">
            <TextField
              label={t("wiki.templates.name")}
              value={name}
              maxLength={limits.name}
              required
              onChange={(event) => setName(event.target.value)}
            />
          </div>
        </div>
        <BodyField
          label={t("wiki.templates.body")}
          value={body}
          onChange={setDraft}
          onUpload={upload}
          workspaceId={workspaceId}
        />
        {canManage && <RequiredSections body={body} required={required} onChange={setRequired} />}
      </DialogBody>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={discard}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending} disabled={!name.trim()}>
          {t("wiki.templates.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
