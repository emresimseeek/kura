import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useAccount } from "@/api/account";
import { useRemoveMember } from "@/api/members";
import { canManageWorkspace, useDeleteWorkspace, useUpdateWorkspace } from "@/api/workspaces";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Section } from "@/components/layout";
import { TextAreaField, TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { SharedWikiPublicSection } from "@/features/public/settings-section";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { leaveFor } from "@/lib/drafts";
import { Form } from "../components/form";

import { SettingsPage } from "../settings-page";

export default function WorkspaceGeneralRoute() {
  const workspace = useWorkspace();
  const account = useAccount();
  const navigate = useNavigate();
  const update = useUpdateWorkspace(workspace.id);
  const remove = useDeleteWorkspace();
  const leave = useRemoveMember(workspace.id);
  const [name, setName] = useState(workspace.name);
  const [slug, setSlug] = useState(workspace.slug);
  const [description, setDescription] = useState(workspace.description);
  const [asking, setAsking] = useState<"delete" | "leave" | null>(null);
  const manage = canManageWorkspace(workspace);

  const save = async () => {
    const saved = await update.mutateAsync({ name, slug, description });
    if (saved.slug !== workspace.slug) {
      await navigate({ to: "/settings/w/$slug/general", params: { slug: saved.slug } });
    }
  };

  return (
    <SettingsPage
      title={t("settings.page.general")}
      description={manage ? undefined : t("settings.readOnly")}
    >
      <Form
        inline
        onSubmit={save}
        submitLabel={t("settings.workspace.save")}
        pending={update.isPending}
        disabled={!manage}
      >
        <TextField
          label={t("settings.name")}
          required
          maxLength={80}
          disabled={!manage}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
        <TextField
          label={t("settings.workspace.slug")}
          description={t("settings.workspace.slugHint")}
          required
          maxLength={40}
          pattern="[a-z0-9\-]+"
          disabled={!manage}
          value={slug}
          onChange={(event) => setSlug(event.target.value.toLowerCase())}
        />
        <TextAreaField
          label={t("settings.description")}
          disabled={!manage}
          value={description}
          onChange={(event) => setDescription(event.target.value)}
        />
      </Form>
      {manage && <SharedWikiPublicSection workspaceId={workspace.id} />}
      <Section
        title={t("settings.workspace.leave")}
        description={t("settings.workspace.leaveHint")}
      >
        <Button variant="outline" onClick={() => setAsking("leave")}>
          {t("settings.workspace.leave")}
        </Button>
      </Section>
      {workspace.role === "owner" && (
        <Section
          title={t("settings.workspace.delete")}
          description={t("settings.workspace.deleteHint")}
        >
          <Button variant="outline" onClick={() => setAsking("delete")}>
            {t("settings.workspace.delete")}
          </Button>
        </Section>
      )}
      <ConfirmDialog
        open={asking === "leave"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.workspace.leave")}
        description={t("settings.workspace.leaveHint")}
        confirmLabel={t("settings.workspace.leave")}
        onConfirm={async () => {
          await leave.mutateAsync(account.id);
          // A full load, so nothing of the workspace stays in memory.
          leaveFor("/");
        }}
      />
      <ConfirmDialog
        open={asking === "delete"}
        onOpenChange={() => setAsking(null)}
        title={t("settings.workspace.delete")}
        description={t("settings.workspace.deleteHint")}
        confirmLabel={t("settings.workspace.delete")}
        confirmText={workspace.name}
        onConfirm={async () => {
          await remove.mutateAsync(workspace.id);
          leaveFor("/");
        }}
      />
    </SettingsPage>
  );
}
