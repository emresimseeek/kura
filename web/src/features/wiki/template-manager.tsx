import { type FormEvent, useId, useState } from "react";
import { limits } from "@/api/limits";
import { useProjects } from "@/api/projects";
import type { Template } from "@/api/types";
import { useTemplateChanges, useTemplates } from "@/api/wiki";
import { useWorkspaces } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Editor } from "@/components/editor";
import { EmptyState } from "@/components/empty-state";
import { ErrorState, FormError } from "@/components/error-state";
import { ListSkeleton } from "@/components/skeletons";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { IconPicker, PageIcon } from "./page-icon";

interface TemplateManagerProps {
  workspaceId: string;
  /** Leave it out for the templates of the whole workspace. */
  projectId?: string;
}

/** Lists, creates, edits and deletes page templates. */
export function TemplateManager({ workspaceId, projectId }: TemplateManagerProps) {
  const templates = useTemplates(workspaceId);
  const workspace = useWorkspaces().data?.find((item) => item.id === workspaceId);
  const project = useProjects(workspaceId, { archived: true }).data?.find(
    (item) => item.id === projectId,
  );
  const canWrite = projectId
    ? project !== undefined && project.access !== "read" && project.archived_at === null
    : workspace !== undefined && workspace.role !== "viewer";
  const { remove } = useTemplateChanges(workspaceId);
  const [editing, setEditing] = useState<Template | "new" | null>(null);
  const [removing, setRemoving] = useState<Template | null>(null);
  const own = templates.data?.filter((item) => item.project_id === (projectId ?? null));

  if (templates.isPending) return <ListSkeleton rows={4} />;
  if (templates.isError) {
    return <ErrorState error={templates.error} onRetry={() => void templates.refetch()} />;
  }
  return (
    <div className="grid gap-3">
      {own?.length === 0 ? (
        <EmptyState
          title={t("wiki.templates.empty")}
          description={t("wiki.templates.emptyDescription")}
          action={
            canWrite ? (
              <Button onClick={() => setEditing("new")}>{t("wiki.templates.create")}</Button>
            ) : undefined
          }
        />
      ) : (
        <>
          {canWrite && (
            <Button variant="outline" className="w-fit" onClick={() => setEditing("new")}>
              {t("wiki.templates.create")}
            </Button>
          )}
          <ul className="divide-y">
            {own?.map((template) => (
              <li key={template.id} className="flex min-h-9 items-center gap-2">
                <PageIcon icon={template.icon} />
                <span className="min-w-0 flex-1 truncate">{template.name}</span>
                {canWrite && (
                  <>
                    <Button variant="ghost" size="sm" onClick={() => setEditing(template)}>
                      {t("common.edit")}
                    </Button>
                    <Button variant="ghost" size="sm" onClick={() => setRemoving(template)}>
                      {t("common.delete")}
                    </Button>
                  </>
                )}
              </li>
            ))}
          </ul>
        </>
      )}
      <Dialog open={editing !== null} onOpenChange={(open) => !open && setEditing(null)}>
        <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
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

interface TemplateFormProps extends TemplateManagerProps {
  template?: Template;
  onDone: () => void;
}

function TemplateForm({ workspaceId, projectId, template, onDone }: TemplateFormProps) {
  const { save } = useTemplateChanges(workspaceId);
  const [name, setName] = useState(template?.name ?? "");
  const [icon, setIcon] = useState(template?.icon ?? "");
  const [body, setBody] = useState(template?.body ?? "");
  const bodyLabel = useId();

  const submit = (event: FormEvent) => {
    event.preventDefault();
    save.mutate(
      { id: template?.id, name: name.trim(), icon, body, project_id: projectId },
      { onSuccess: onDone },
    );
  };

  return (
    <form onSubmit={submit} className="grid gap-4">
      <div className="flex items-end gap-2">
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
      <fieldset className="grid min-w-0 gap-2" aria-labelledby={bodyLabel}>
        <Label id={bodyLabel}>{t("wiki.templates.body")}</Label>
        <Editor
          value={body}
          onChange={setBody}
          workspaceId={workspaceId}
          placeholder={t("wiki.templates.body")}
        />
      </fieldset>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" pending={save.isPending} disabled={!name.trim()}>
          {t("wiki.templates.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
