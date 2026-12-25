import {
  History,
  KeyRound,
  Pencil,
  Plus,
  Send,
  Trash2,
  Webhook as WebhookIcon,
} from "lucide-react";
import { useState } from "react";
import {
  useAdminWorkspaces,
  useDeleteWebhook,
  useRotateSecret,
  useTestWebhook,
  useWebhooks,
} from "@/api/admin";
import type { Webhook } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { Actions } from "@/components/layout";
import { RowMenu } from "@/components/row-menu";
import { Button } from "@/components/ui/button";
import { DialogBody } from "@/components/ui/dialog";
import { DropdownMenuItem, DropdownMenuSeparator } from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { Deliveries } from "../admin/deliveries";
import { WebhookForm } from "../admin/webhook-form";
import { CopyField, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { WebhooksSkeleton } from "../skeletons";

export default function AdminWebhooksRoute() {
  const webhooks = useWebhooks();
  const workspaces = useAdminWorkspaces().data ?? [];
  const remove = useDeleteWebhook();
  const rotate = useRotateSecret();
  const test = useTestWebhook();
  const [editing, setEditing] = useState<Webhook | "new" | null>(null);
  const [showing, setShowing] = useState<Webhook | null>(null);
  const [asking, setAsking] = useState<{ webhook: Webhook; kind: "rotate" | "delete" } | null>(
    null,
  );
  const rotating = asking?.kind === "rotate";
  const askLabel = rotating ? t("settings.webhooks.rotate") : t("common.delete");

  return (
    <SettingsPage
      title={t("settings.page.webhooks")}
      howTo="webhooks"
      actions={
        <Button onClick={() => setEditing("new")}>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.webhooks.create")}
        </Button>
      }
    >
      <FormError error={test.error} />
      <Loaded query={webhooks} skeleton={<WebhooksSkeleton />}>
        {(data) => (
          <Rows
            items={data}
            rowKey={(webhook) => webhook.id}
            empty={{
              icon: WebhookIcon,
              title: t("settings.webhooks.empty"),
              description: t("settings.webhooks.emptyHint"),
              action: (
                <Button variant="outline" onClick={() => setEditing("new")}>
                  {t("settings.webhooks.create")}
                </Button>
              ),
            }}
          >
            {(webhook) => (
              <>
                <RowText
                  title={webhook.name}
                  meta={[
                    webhook.enabled ? t("settings.on") : t("settings.off"),
                    workspaces.find((item) => item.id === webhook.workspace_id)?.name,
                    webhook.url,
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                />
                <Actions className="text-muted-foreground">
                  <RowMenu label={t("common.actionsFor", { name: webhook.name })}>
                    <DropdownMenuItem onSelect={() => setShowing(webhook)}>
                      <History aria-hidden="true" />
                      {t("settings.webhooks.deliveries")}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      disabled={test.isPending}
                      // The deliveries show how it went.
                      onSelect={() =>
                        test.mutate(webhook.id, { onSuccess: () => setShowing(webhook) })
                      }
                    >
                      <Send aria-hidden="true" />
                      {t("settings.webhooks.test")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setEditing(webhook)}>
                      <Pencil aria-hidden="true" />
                      {t("common.edit")}
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => setAsking({ webhook, kind: "rotate" })}>
                      <KeyRound aria-hidden="true" />
                      {t("settings.webhooks.rotate")}
                    </DropdownMenuItem>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      variant="destructive"
                      onSelect={() => setAsking({ webhook, kind: "delete" })}
                    >
                      <Trash2 aria-hidden="true" />
                      {t("common.delete")}
                    </DropdownMenuItem>
                  </RowMenu>
                </Actions>
              </>
            )}
          </Rows>
        )}
      </Loaded>
      <Modal
        open={editing !== null}
        onOpenChange={() => setEditing(null)}
        title={editing === "new" ? t("settings.webhooks.create") : (editing?.name ?? "")}
        className="sm:max-w-lg"
      >
        {editing && (
          <WebhookForm
            webhook={editing === "new" ? null : editing}
            onDone={() => setEditing(null)}
          />
        )}
      </Modal>
      <Modal
        open={showing !== null}
        onOpenChange={() => setShowing(null)}
        title={t("settings.webhooks.deliveriesOf", { name: showing?.name ?? "" })}
        className="sm:max-w-lg"
      >
        <DialogBody>{showing && <Deliveries webhookId={showing.id} />}</DialogBody>
      </Modal>
      <Modal
        open={rotate.data !== undefined}
        onOpenChange={() => rotate.reset()}
        title={t("settings.webhooks.secret")}
      >
        <CopyField label={t("settings.webhooks.secret")} value={rotate.data?.secret ?? ""} once />
      </Modal>
      <ConfirmDialog
        open={asking !== null}
        onOpenChange={() => setAsking(null)}
        title={askLabel}
        description={
          rotating ? t("settings.webhooks.rotateHint") : t("settings.webhooks.deleteHint")
        }
        confirmLabel={askLabel}
        onConfirm={() =>
          rotating
            ? rotate.mutateAsync(asking?.webhook.id ?? "")
            : remove.mutateAsync(asking?.webhook.id ?? "")
        }
      />
    </SettingsPage>
  );
}
