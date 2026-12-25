import { Pencil, Plus, Trash2, TriangleAlert } from "lucide-react";
import { useState } from "react";
import {
  useCreateErrorSource,
  useDeleteErrorSource,
  useErrorSources,
  useUpdateErrorSource,
} from "@/api/error-sources";
import type { CreatedErrorSource, ErrorSource } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { formatRelative } from "@/lib/format";
import { CheckRow, CopyField, DoneFooter, Form, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

/** Webhook error ingestion sources for a project. Management requires a browser session. */
export default function ProjectErrorSourcesRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const locked = !manage || project.archived_at !== null;
  const sources = useErrorSources(project.id, manage);
  const update = useUpdateErrorSource(project.id);
  const remove = useDeleteErrorSource(project.id);

  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<ErrorSource | null>(null);
  const [removing, setRemoving] = useState<ErrorSource | null>(null);

  return (
    <SettingsPage
      title={t("agents.errorSources.title")}
      howTo="errorSources"
      description={notice}
      actions={
        manage && !locked ? (
          <Button size="sm" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="bar-icon" />
            {t("agents.errorSources.add")}
          </Button>
        ) : undefined
      }
    >
      {!manage ? (
        <p className="text-muted-foreground text-sm">{t("settings.readOnly")}</p>
      ) : (
        <Loaded query={sources} skeleton={<RowsSkeleton two rows={2} icons={2} />}>
          {(items) => (
            <Rows
              items={items}
              rowKey={(src) => src.id}
              empty={{
                icon: TriangleAlert,
                title: t("agents.errorSources.empty"),
                description: t("agents.errorSources.emptyHint"),
                action: !locked ? (
                  <Button variant="outline" onClick={() => setCreating(true)}>
                    {t("agents.errorSources.add")}
                  </Button>
                ) : undefined,
              }}
            >
              {(src) => (
                <>
                  <RowText
                    title={src.name}
                    meta={
                      <span className="grid gap-0.5">
                        <span className="tabular-nums">
                          {[
                            `${src.token_prefix}…`,
                            t("agents.errorSources.perHour", { count: src.max_per_hour }),
                            src.last_used_at
                              ? t("agents.errorSources.lastUsed", {
                                  when: formatRelative(src.last_used_at),
                                })
                              : t("agents.errorSources.neverUsed"),
                          ].join(" · ")}
                        </span>
                        {src.dropped_note && (
                          <span className="text-[var(--tag-amber)]">{src.dropped_note}</span>
                        )}
                      </span>
                    }
                  />
                  <Actions>
                    <Switch
                      checked={src.enabled}
                      disabled={locked || update.isPending}
                      aria-label={t("agents.errorSources.enabled")}
                      onCheckedChange={(enabled) =>
                        update.mutate({ id: src.id, input: { enabled } })
                      }
                    />
                    <IconButton
                      disabled={locked}
                      label={t("agents.errorSources.editTitle", { name: src.name })}
                      onClick={() => setEditing(src)}
                    >
                      <Pencil aria-hidden="true" />
                    </IconButton>
                    <IconButton
                      disabled={locked}
                      label={t("common.actionsFor", { name: src.name })}
                      onClick={() => setRemoving(src)}
                    >
                      <Trash2 aria-hidden="true" />
                    </IconButton>
                  </Actions>
                </>
              )}
            </Rows>
          )}
        </Loaded>
      )}

      {creating && (
        <CreateErrorSourceDialog projectId={project.id} onClose={() => setCreating(false)} />
      )}
      {editing && (
        <EditErrorSourceDialog
          projectId={project.id}
          source={editing}
          onClose={() => setEditing(null)}
        />
      )}
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("agents.errorSources.removeTitle", { name: removing?.name ?? "" })}
        description={t("agents.errorSources.removeDescription")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function CreateErrorSourceDialog({
  projectId,
  onClose,
}: {
  projectId: string;
  onClose: () => void;
}) {
  const create = useCreateErrorSource(projectId);
  const [name, setName] = useState("");
  const [maxPerHour, setMaxPerHour] = useState("10");
  const [enabled, setEnabled] = useState(true);
  const [created, setCreated] = useState<CreatedErrorSource | null>(null);

  return (
    <Modal
      open
      stays={Boolean(created)}
      onOpenChange={(open) => !open && onClose()}
      title={created ? t("agents.errorSources.createdTitle") : t("agents.errorSources.add")}
    >
      {created ? (
        <div className="grid gap-4 p-6 pt-2">
          <CopyField label={t("agents.errorSources.token")} value={created.token} once />
          <CopyField label={t("agents.errorSources.url")} value={created.url} once />
          <DoneFooter onDone={onClose} />
        </div>
      ) : (
        <Form
          submitLabel={t("agents.errorSources.add")}
          pending={create.isPending}
          error={create.error}
          disabled={!name.trim()}
          onSubmit={async () => {
            const num = Math.max(1, Math.min(100, Number(maxPerHour) || 10));
            setCreated(await create.mutateAsync({ name: name.trim(), max_per_hour: num, enabled }));
          }}
        >
          <TextField
            label={t("agents.errorSources.name")}
            value={name}
            placeholder="Uptime Kuma"
            onChange={(event) => setName(event.target.value)}
          />
          <TextField
            type="number"
            min={1}
            max={100}
            label={t("agents.errorSources.maxPerHour")}
            value={maxPerHour}
            onChange={(event) => setMaxPerHour(event.target.value)}
          />
          <CheckRow
            label={t("agents.errorSources.enabled")}
            checked={enabled}
            onChange={setEnabled}
          />
        </Form>
      )}
    </Modal>
  );
}

function EditErrorSourceDialog({
  projectId,
  source,
  onClose,
}: {
  projectId: string;
  source: ErrorSource;
  onClose: () => void;
}) {
  const update = useUpdateErrorSource(projectId);
  const [name, setName] = useState(source.name);
  const [maxPerHour, setMaxPerHour] = useState(String(source.max_per_hour));
  const [enabled, setEnabled] = useState(source.enabled);

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.errorSources.editTitle", { name: source.name })}
    >
      <Form
        submitLabel={t("settings.save")}
        pending={update.isPending}
        error={update.error}
        disabled={!name.trim()}
        onSubmit={async () => {
          const num = Math.max(1, Math.min(100, Number(maxPerHour) || 10));
          await update.mutateAsync({
            id: source.id,
            input: { name: name.trim(), max_per_hour: num, enabled },
          });
          onClose();
        }}
      >
        <TextField
          label={t("agents.errorSources.name")}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        <TextField
          type="number"
          min={1}
          max={100}
          label={t("agents.errorSources.maxPerHour")}
          value={maxPerHour}
          onChange={(event) => setMaxPerHour(event.target.value)}
        />
        <CheckRow
          label={t("agents.errorSources.enabled")}
          checked={enabled}
          onChange={setEnabled}
        />
      </Form>
    </Modal>
  );
}
