import { useQueryClient } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useState } from "react";
import { renderSVG } from "uqr";
import {
  useAccount,
  useConfirmTwoFactor,
  useDisableTwoFactor,
  useStartTwoFactor,
} from "@/api/account";
import { keys } from "@/api/keys";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Section } from "@/components/layout";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CopyField, Form, Modal } from "./form";

export function TwoFactor() {
  const account = useAccount();
  const queryClient = useQueryClient();
  const disable = useDisableTwoFactor();
  const [open, setOpen] = useState<"on" | "off" | null>(null);
  const [password, setPassword] = useState("");

  const close = () => {
    setOpen(null);
    setPassword("");
    // Only now, so the recovery codes are not swept away by a refresh of the account.
    void queryClient.invalidateQueries({ queryKey: keys.account });
  };

  return (
    <Section
      title={t("settings.security.twoFactor")}
      description={t("settings.security.twoFactorHint")}
    >
      <div className="flex flex-wrap items-center gap-3">
        <span className="font-medium">
          {account.two_factor ? t("settings.on") : t("settings.off")}
        </span>
        <Button variant="outline" onClick={() => setOpen(account.two_factor ? "off" : "on")}>
          {account.two_factor ? t("settings.security.turnOff") : t("settings.security.turnOn")}
        </Button>
      </div>
      <Modal open={open === "on"} onOpenChange={close} title={t("settings.security.turnOn")}>
        <Enrol onDone={close} />
      </Modal>
      <ConfirmDialog
        open={open === "off"}
        onOpenChange={close}
        title={t("settings.security.turnOff")}
        description={t("settings.security.twoFactorHint")}
        confirmLabel={t("settings.security.turnOff")}
        onConfirm={() => disable.mutateAsync(password)}
      >
        {account.has_password && (
          <TextField
            label={t("settings.security.current")}
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        )}
      </ConfirmDialog>
    </Section>
  );
}

function Enrol({ onDone }: { onDone: () => void }) {
  const account = useAccount();
  const start = useStartTwoFactor();
  const confirm = useConfirmTwoFactor();
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");

  if (confirm.data) {
    return <RecoveryCodes codes={confirm.data.recovery_codes} onDone={onDone} />;
  }
  if (!start.data) {
    return (
      <Form
        onSubmit={() => start.mutateAsync(password)}
        submitLabel={t("settings.security.turnOn")}
        pending={start.isPending}
        error={start.error}
      >
        {account.has_password && (
          <TextField
            label={t("settings.security.current")}
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(event) => setPassword(event.target.value)}
          />
        )}
      </Form>
    );
  }
  // Drawn here, so the secret never leaves the browser. A QR code needs dark on light.
  const svg = renderSVG(start.data.uri, { border: 2 });
  return (
    <Form
      onSubmit={() => confirm.mutateAsync(code.trim())}
      submitLabel={t("settings.security.confirm")}
      pending={confirm.isPending}
      error={confirm.error}
    >
      <p>{t("settings.security.scan")}</p>
      <img
        src={`data:image/svg+xml;utf8,${encodeURIComponent(svg)}`}
        alt={t("settings.security.qr")}
        className="mx-auto size-44 rounded-lg border bg-white"
      />
      <CopyField label={t("settings.security.secret")} value={start.data.secret} />
      <TextField
        label={t("settings.security.code")}
        inputMode="numeric"
        autoComplete="one-time-code"
        required
        value={code}
        onChange={(event) => setCode(event.target.value)}
      />
    </Form>
  );
}

function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const text = codes.join("\n");
  return (
    <div className="grid gap-4">
      <p>{t("settings.security.recoveryHint")}</p>
      <ul aria-label={t("settings.security.recovery")} className="grid grid-cols-2 gap-1 font-mono">
        {codes.map((code) => (
          <li key={code}>{code}</li>
        ))}
      </ul>
      <CopyField label={t("settings.security.recovery")} value={codes.join(" ")} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="outline" asChild>
          <a
            href={`data:text/plain;charset=utf-8,${encodeURIComponent(`${text}\n`)}`}
            download="kura-recovery-codes.txt"
          >
            <Download aria-hidden="true" />
            {t("settings.download")}
          </a>
        </Button>
        <Button onClick={onDone}>{t("settings.done")}</Button>
      </div>
    </div>
  );
}
