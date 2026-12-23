import { useState } from "react";
import { toast } from "sonner";
import {
  useDeleteIssueTemplate,
  useIssueTemplates,
  useUpdateIssueTemplate,
} from "@/api/issue-templates";
import { limits } from "@/api/limits";
import { canWriteProject } from "@/api/projects";
import type { IssueTemplate } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IssueTypeIcon } from "@/components/issue-icons";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { TextField } from "@/components/text-field";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import { errorMessage } from "@/lib/errors";
import { Form, Modal } from "../components/form";
import { Loaded, Rows } from "../components/layout";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

export default function ProjectIssueTemplatesRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage } = useManage();
  const canEdit = canWriteProject(project);
  const templates = useIssueTemplates(project.id);
  const update = useUpdateIssueTemplate(project.id);
  const remove = useDeleteIssueTemplate(project.id);
  const [renaming, setRenaming] = useState<IssueTemplate | null>(null);
  const [removing, setRemoving] = useState<IssueTemplate | null>(null);

  const copyLink = async ({ id }: IssueTemplate) => {
    const search = new URLSearchParams({ project: project.key, template: id });
    const address = `${window.location.origin}/w/${workspace.slug}/new?${search}`;
    if (await copyText(address)) toast.success(t("issues.action.linkCopied"));
    else toast.error(t("common.copyFailed"));
  };
  const setDefault = ({ id, is_default }: IssueTemplate) =>
    update.mutate(
      { id, is_default: !is_default },
      { onError: (error) => void toast.error(errorMessage(error)) },
    );

  return (
    <SettingsPage title={t("settings.page.issueTemplates")}>
      <Loaded query={templates} skeleton={<RowsSkeleton picture="size-4" icons={1} />}>
        {(data) => (
          <Rows
            items={data}
            rowKey={(template) => template.id}
            empty={{ title: t("settings.issueTemplates.empty") }}
          >
            {(template) => (
              <>
                <TemplateFacts template={template} />
                <Actions className="text-muted-foreground">
                  {template.is_default && <span>{t("settings.issueTemplates.default")}</span>}
                  {canEdit && (
                    <RowMenu label={t("common.actionsFor", { name: template.name })}>
                      <DropdownMenuItem onSelect={() => setRenaming(template)}>
                        {t("settings.rename")}
                      </DropdownMenuItem>
                      <DropdownMenuItem onSelect={() => void copyLink(template)}>
                        {t("issues.action.copyLink")}
                      </DropdownMenuItem>
                      {manage && template.sub_issues.length === 0 && (
                        <DropdownMenuItem onSelect={() => setDefault(template)}>
                          {t(
                            template.is_default
                              ? "settings.issueTemplates.noDefault"
                              : "settings.issueTemplates.makeDefault",
                          )}
                        </DropdownMenuItem>
                      )}
                      <DropdownMenuSeparator />
                      <DropdownMenuItem
                        variant="destructive"
                        onSelect={() => setRemoving(template)}
                      >
                        {t("common.delete")}
                      </DropdownMenuItem>
                    </RowMenu>
                  )}
                </Actions>
              </>
            )}
          </Rows>
        )}
      </Loaded>
      <Modal
        open={renaming !== null}
        onOpenChange={() => setRenaming(null)}
        title={t("settings.rename")}
      >
        {renaming && <RenameForm template={renaming} onDone={() => setRenaming(null)} />}
      </Modal>
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.deleteTitle", { name: removing?.name ?? "" })}
        description={t("settings.issueTemplates.deleteHint")}
        confirmLabel={t("common.delete")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

/** Its type, its name and how much comes with it, on one line. */
function TemplateFacts({ template }: { template: IssueTemplate }) {
  const type = useProject().types.find((item) => item.id === template.type_id);
  const count = template.sub_issues.length;
  return (
    <>
      {type ? <IssueTypeIcon type={type} /> : <span className="size-4 shrink-0" />}
      <span className="flex min-w-0 flex-1 items-baseline gap-2">
        <span className="truncate font-medium">{template.name}</span>
        {count > 0 && (
          <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
            {t("settings.issueTemplates.subIssues", { count })}
          </span>
        )}
      </span>
    </>
  );
}

function RenameForm({ template, onDone }: { template: IssueTemplate; onDone: () => void }) {
  const update = useUpdateIssueTemplate(template.project_id);
  const [name, setName] = useState(template.name);
  return (
    <Form
      onSubmit={async () => {
        await update.mutateAsync({ id: template.id, name });
        onDone();
      }}
      submitLabel={t("common.save")}
      pending={update.isPending}
      error={update.error}
      messages={{ exists: t("settings.issueTemplates.taken") }}
    >
      <TextField
        label={t("issues.template.name")}
        required
        maxLength={limits.name}
        autoComplete="off"
        value={name}
        onChange={(event) => setName(event.target.value)}
      />
    </Form>
  );
}
