import { ExternalLink } from "lucide-react";
import { useState } from "react";
import { useAddGitToken, useGitTokenForm, useStartGitApp } from "@/api/git";
import type { GitAccount, GitAppForm } from "@/api/types";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { FieldLegend, FieldSet } from "@/components/ui/field";
import { RadioGroup } from "@/components/ui/radio-group";
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { Form, Modal, RadioRow } from "../components/form";

export type Way = "app" | "token";

/** GitHub takes the description of the app only as a form that the browser sends. */
function leaveFor({ action, manifest }: GitAppForm) {
  const form = document.createElement("form");
  form.method = "post";
  form.action = action;
  const field = document.createElement("input");
  field.type = "hidden";
  field.name = "manifest";
  field.value = manifest;
  form.append(field);
  document.body.append(form);
  form.submit();
}

/** Connects a GitHub account to the workspace, by an app of its own or by a token. */
export function ConnectAccount({
  way,
  onChange,
  onConnected,
}: {
  way: Way | null;
  onChange: (way: Way | null) => void;
  onConnected: (account: GitAccount) => void;
}) {
  return (
    <Modal open={way !== null} onOpenChange={() => onChange(null)} title={t("git.connect")}>
      {way === "app" && <AppForm onToken={() => onChange("token")} />}
      {way === "token" && <TokenForm onApp={() => onChange("app")} onConnected={onConnected} />}
    </Modal>
  );
}

function OtherWay({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <div>
      <Button type="button" variant="link" className="h-auto p-0" onClick={onClick}>
        {label}
      </Button>
    </div>
  );
}

function AppForm({ onToken }: { onToken: () => void }) {
  const start = useStartGitApp(useWorkspace().id);
  const [whose, setWhose] = useState("own");
  const [name, setName] = useState("");
  const [leaving, setLeaving] = useState(false);
  return (
    <Form
      onSubmit={async () => {
        leaveFor(await start.mutateAsync(whose === "own" ? "" : name.trim()));
        setLeaving(true);
      }}
      submitLabel={t("git.form.go")}
      pending={start.isPending || leaving}
      error={start.error}
    >
      <FieldSet className="gap-2">
        <FieldLegend variant="label">{t("git.form.whose")}</FieldLegend>
        <RadioGroup aria-label={t("git.form.whose")} value={whose} onValueChange={setWhose}>
          <RadioRow value="own" label={t("git.form.own")} />
          <RadioRow value="organization" label={t("git.form.organization")} />
        </RadioGroup>
      </FieldSet>
      {whose === "organization" && (
        <TextField
          label={t("git.form.name")}
          description={t("git.form.nameHint")}
          required
          maxLength={39}
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={name}
          onChange={(event) => setName(event.target.value)}
        />
      )}
      <p className="text-muted-foreground">{t("git.form.rights")}</p>
      <p className="text-muted-foreground">{t("git.form.appName")}</p>
      <p className="text-muted-foreground">{t("git.form.logoHint")}</p>
      {window.location.protocol !== "https:" && <p>{t("git.unreachable")}</p>}
      <OtherWay label={t("git.form.useToken")} onClick={onToken} />
    </Form>
  );
}

function TokenForm({
  onApp,
  onConnected,
}: {
  onApp: () => void;
  onConnected: (account: GitAccount) => void;
}) {
  const workspace = useWorkspace();
  const add = useAddGitToken(workspace.id);
  const form = useGitTokenForm(workspace.id);
  const [token, setToken] = useState("");
  return (
    <Form
      onSubmit={async (shown) => {
        // A password manager can fill a field without an event. What is seen counts.
        onConnected(await add.mutateAsync(String(shown.get("token") ?? "").trim()));
      }}
      submitLabel={t("git.form.connect")}
      pending={add.isPending}
      error={add.error}
    >
      <p className="text-muted-foreground">{t("git.form.tokenHint")}</p>
      <div className="grid justify-items-start gap-2">
        <Button type="button" variant="outline" asChild>
          <a href={form.data?.url} target="_blank" rel="noreferrer">
            {t("git.form.create")}
            <ExternalLink aria-hidden="true" />
          </a>
        </Button>
        <p className="text-muted-foreground">{t("git.form.createHint")}</p>
      </div>
      <TextField
        label={t("git.token")}
        name="token"
        type="password"
        autoComplete="off"
        required
        value={token}
        onChange={(event) => setToken(event.target.value)}
      />
      <OtherWay label={t("git.form.useApp")} onClick={onApp} />
    </Form>
  );
}
