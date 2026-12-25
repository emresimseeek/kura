import { Globe, Pencil, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  useCreateMCPServer,
  useDeleteMCPServer,
  useMCPServers,
  useUpdateMCPServer,
} from "@/api/agents";
import type { AgentMCPServer } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { CheckRow, Form, Modal } from "../components/form";
import { Loaded, Rows, RowText } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { RowsSkeleton } from "../skeletons";

/** Personal external documentation MCP servers passed to the owner's agents. */
export default function MCPServersRoute() {
  const servers = useMCPServers();
  const update = useUpdateMCPServer();
  const remove = useDeleteMCPServer();
  const [editing, setEditing] = useState<AgentMCPServer | "new" | null>(null);
  const [removing, setRemoving] = useState<AgentMCPServer | null>(null);

  return (
    <SettingsPage
      title={t("agents.mcp.title")}
      howTo="docsServers"
      description={
        <span>
          {t("agents.mcp.hint")} {t("agents.mcp.perAgentNote")}
        </span>
      }
      actions={
        <Button size="sm" onClick={() => setEditing("new")}>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("agents.mcp.add")}
        </Button>
      }
    >
      <Loaded query={servers} skeleton={<RowsSkeleton two rows={2} icons={2} />}>
        {(items) => (
          <Rows
            items={items}
            rowKey={(server) => server.id}
            empty={{
              icon: Globe,
              title: t("agents.mcp.empty"),
              action: (
                <Button variant="outline" onClick={() => setEditing("new")}>
                  {t("agents.mcp.add")}
                </Button>
              ),
            }}
          >
            {(server) => (
              <>
                <RowText
                  title={server.name}
                  meta={[
                    server.url,
                    server.builtin ? t("agents.mcp.builtin") : null,
                    t(server.has_key ? "agents.mcp.keyHas" : "agents.mcp.keyNone"),
                  ]
                    .filter(Boolean)
                    .join(" · ")}
                />
                <Actions>
                  <Switch
                    checked={server.enabled}
                    aria-label={t("agents.mcp.enabled")}
                    disabled={update.isPending}
                    onCheckedChange={(enabled) => update.mutate({ id: server.id, enabled })}
                  />
                  <IconButton
                    label={t("agents.mcp.editTitle", { name: server.name })}
                    onClick={() => setEditing(server)}
                  >
                    <Pencil aria-hidden="true" />
                  </IconButton>
                  {server.builtin ? (
                    <span className="size-7 shrink-0 [--pull:6px]" aria-hidden="true" />
                  ) : (
                    <IconButton
                      label={t("common.actionsFor", { name: server.name })}
                      onClick={() => setRemoving(server)}
                    >
                      <Trash2 aria-hidden="true" />
                    </IconButton>
                  )}
                </Actions>
              </>
            )}
          </Rows>
        )}
      </Loaded>

      <Modal
        open={editing !== null}
        onOpenChange={(open) => !open && setEditing(null)}
        title={
          editing === "new"
            ? t("agents.mcp.add")
            : t("agents.mcp.editTitle", { name: editing?.name ?? "" })
        }
      >
        {editing === "new" ? (
          <CreateMCPServerForm onDone={() => setEditing(null)} />
        ) : editing ? (
          <EditMCPServerForm server={editing} onDone={() => setEditing(null)} />
        ) : null}
      </Modal>

      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title={t("agents.mcp.removeTitle", { name: removing?.name ?? "" })}
        description={t("agents.mcp.removeDescription")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => remove.mutateAsync(removing?.id ?? "")}
      />
    </SettingsPage>
  );
}

function CreateMCPServerForm({ onDone }: { onDone: () => void }) {
  const create = useCreateMCPServer();
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [key, setKey] = useState("");
  const [enabled, setEnabled] = useState(true);

  return (
    <Form
      submitLabel={t("agents.mcp.add")}
      pending={create.isPending}
      error={create.error}
      disabled={!name.trim() || !url.trim()}
      onSubmit={async () => {
        await create.mutateAsync({
          name: name.trim(),
          url: url.trim(),
          ...(key.trim() ? { key: key.trim() } : {}),
          enabled,
        });
        onDone();
      }}
    >
      <TextField
        label={t("agents.mcp.name")}
        description={t("agents.mcp.nameHint")}
        value={name}
        placeholder="docs"
        autoComplete="off"
        spellCheck={false}
        onChange={(event) => setName(event.target.value)}
      />
      <TextField
        label={t("agents.mcp.url")}
        description={t("agents.mcp.urlHint")}
        value={url}
        placeholder="https://mcp.example.com/mcp"
        autoComplete="off"
        spellCheck={false}
        onChange={(event) => setUrl(event.target.value)}
      />
      <TextField
        type="password"
        label={t("agents.mcp.key")}
        placeholder={t("agents.mcp.keyPlaceholder")}
        value={key}
        autoComplete="new-password"
        onChange={(event) => setKey(event.target.value)}
      />
      <CheckRow label={t("agents.mcp.enabled")} checked={enabled} onChange={setEnabled} />
    </Form>
  );
}

function EditMCPServerForm({ server, onDone }: { server: AgentMCPServer; onDone: () => void }) {
  const update = useUpdateMCPServer();
  const [name, setName] = useState(server.name);
  const [url, setUrl] = useState(server.url);
  const [key, setKey] = useState("");
  const [clearKey, setClearKey] = useState(false);
  const [enabled, setEnabled] = useState(server.enabled);
  const isBuiltin = Boolean(server.builtin);
  const urlChanged = !isBuiltin && url.trim() !== server.url;

  return (
    <Form
      submitLabel={t("settings.save")}
      pending={update.isPending}
      error={update.error}
      disabled={!isBuiltin && (!name.trim() || !url.trim())}
      onSubmit={async () => {
        await update.mutateAsync({
          id: server.id,
          ...(!isBuiltin ? { name: name.trim(), url: url.trim() } : {}),
          ...(clearKey ? { key: "" } : key.trim() ? { key: key.trim() } : {}),
          enabled,
        });
        onDone();
      }}
    >
      <TextField
        label={t("agents.mcp.name")}
        description={isBuiltin ? t("agents.mcp.builtin") : t("agents.mcp.nameHint")}
        value={name}
        disabled={isBuiltin}
        autoComplete="off"
        spellCheck={false}
        onChange={(event) => setName(event.target.value)}
      />
      <TextField
        label={t("agents.mcp.url")}
        description={
          urlChanged && server.has_key ? t("agents.mcp.keyUrlNote") : t("agents.mcp.urlHint")
        }
        value={url}
        disabled={isBuiltin}
        autoComplete="off"
        spellCheck={false}
        onChange={(event) => setUrl(event.target.value)}
      />
      <TextField
        type="password"
        label={t("agents.mcp.key")}
        placeholder={server.has_key ? t("agents.mcp.keySaved") : t("agents.mcp.keyPlaceholder")}
        value={key}
        disabled={clearKey}
        autoComplete="new-password"
        onChange={(event) => setKey(event.target.value)}
      />
      {server.has_key && (
        <CheckRow label={t("agents.mcp.keyClear")} checked={clearKey} onChange={setClearKey} />
      )}
      <CheckRow label={t("agents.mcp.enabled")} checked={enabled} onChange={setEnabled} />
    </Form>
  );
}
