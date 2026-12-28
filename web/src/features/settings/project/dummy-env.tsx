import { Check, Pencil, Plus, Trash2, X } from "lucide-react";
import { useState } from "react";
import { useDeleteProjectEnv, useProjectEnv, useSetProjectEnv } from "@/api/runners";
import type { ProjectEnvVar } from "@/api/types";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { Form, Modal } from "../components/form";

/** Parses multiline .env text into {name, value} pairs, skipping blanks and comments. */
export function parseDotEnv(text: string): { name: string; value: string }[] {
  const out = new Map<string, string>();
  for (const rawLine of text.split(/\r?\n/)) {
    let line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    if (line.startsWith("export ")) line = line.slice(7).trim();
    const eq = line.indexOf("=");
    if (eq <= 0) continue;
    const name = line.slice(0, eq).trim();
    if (!name) continue;
    let value = line.slice(eq + 1);
    const trimmed = value.trim();
    if (
      trimmed.length >= 2 &&
      ((trimmed.startsWith('"') && trimmed.endsWith('"')) ||
        (trimmed.startsWith("'") && trimmed.endsWith("'")))
    ) {
      value = trimmed.slice(1, -1);
    } else {
      value = trimmed;
    }
    out.set(name, value);
  }
  return [...out.entries()].map(([name, value]) => ({ name, value }));
}

interface PendingRow {
  key: string;
  name: string;
  value: string;
  error?: string;
}

/** Non-secret dummy environment table for project build workers with inline server refusals. */
export function DummyEnvSection({ projectId, locked }: { projectId: string; locked: boolean }) {
  const envQuery = useProjectEnv(projectId);
  const saveEnv = useSetProjectEnv(projectId);
  const deleteEnv = useDeleteProjectEnv(projectId);

  const [pendingRows, setPendingRows] = useState<PendingRow[]>([]);
  const [editingName, setEditingName] = useState<string | null>(null);
  const [editValue, setEditValue] = useState("");
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [pasteOpen, setPasteOpen] = useState(false);

  const items = envQuery.data ?? [];

  const saveExisting = async (name: string, value: string) => {
    setRowErrors((prev) => {
      const next = { ...prev };
      delete next[name];
      return next;
    });
    try {
      await saveEnv.mutateAsync({ name, value });
      setEditingName(null);
    } catch (error) {
      setRowErrors((prev) => ({ ...prev, [name]: errorMessage(error) }));
    }
  };

  const removeExisting = async (name: string) => {
    setRowErrors((prev) => {
      const next = { ...prev };
      delete next[name];
      return next;
    });
    try {
      await deleteEnv.mutateAsync(name);
    } catch (error) {
      setRowErrors((prev) => ({ ...prev, [name]: errorMessage(error) }));
    }
  };

  const addBlankRow = () => {
    setPendingRows((prev) => [...prev, { key: crypto.randomUUID(), name: "", value: "" }]);
  };

  const savePending = async (row: PendingRow) => {
    const cleanName = row.name.trim();
    if (!cleanName) {
      setPendingRows((prev) =>
        prev.map((item) =>
          item.key === row.key ? { ...item, error: t("agents.project.env.name") } : item,
        ),
      );
      return;
    }
    try {
      await saveEnv.mutateAsync({ name: cleanName, value: row.value });
      setPendingRows((prev) => prev.filter((item) => item.key !== row.key));
    } catch (error) {
      setPendingRows((prev) =>
        prev.map((item) => (item.key === row.key ? { ...item, error: errorMessage(error) } : item)),
      );
    }
  };

  const applyPasted = async (raw: string) => {
    const entries = parseDotEnv(raw);
    const failed: PendingRow[] = [];
    for (const entry of entries) {
      try {
        await saveEnv.mutateAsync(entry);
      } catch (error) {
        failed.push({
          key: crypto.randomUUID(),
          name: entry.name,
          value: entry.value,
          error: errorMessage(error),
        });
      }
    }
    if (failed.length > 0) {
      setPendingRows((prev) => [...prev, ...failed]);
    }
    setPasteOpen(false);
  };

  const hasRows = items.length > 0 || pendingRows.length > 0;

  return (
    <div className="grid gap-3 pt-1">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <h3 className="font-medium text-sm">{t("agents.project.env.title")}</h3>
          <p className="text-muted-foreground text-xs">{t("agents.project.env.hint")}</p>
        </div>
        {!locked && (
          <div className="flex shrink-0 items-center gap-2">
            <Button type="button" variant="outline" size="sm" onClick={() => setPasteOpen(true)}>
              {t("agents.project.env.paste")}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={addBlankRow}>
              <Plus aria-hidden="true" />
              {t("agents.project.env.add")}
            </Button>
          </div>
        )}
      </div>

      {!hasRows ? (
        <p className="text-muted-foreground text-[13px]">{t("agents.project.env.empty")}</p>
      ) : (
        <div className="overflow-x-auto">
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="w-[38%] pl-0">{t("agents.project.env.name")}</TableHead>
                <TableHead>{t("agents.project.env.value")}</TableHead>
                <TableHead className="w-20 pr-0" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((item) => (
                <ExistingEnvRow
                  key={item.name}
                  item={item}
                  locked={locked}
                  editing={editingName === item.name}
                  editValue={editValue}
                  error={rowErrors[item.name]}
                  saving={saveEnv.isPending && saveEnv.variables.name === item.name}
                  removing={deleteEnv.isPending && deleteEnv.variables === item.name}
                  onStartEdit={() => {
                    setEditingName(item.name);
                    setEditValue(item.value);
                  }}
                  onEditValue={setEditValue}
                  onSave={() => void saveExisting(item.name, editValue)}
                  onCancel={() => {
                    setEditingName(null);
                    setRowErrors((prev) => {
                      const next = { ...prev };
                      delete next[item.name];
                      return next;
                    });
                  }}
                  onRemove={() => void removeExisting(item.name)}
                />
              ))}
              {pendingRows.map((row) => (
                <PendingEnvRow
                  key={row.key}
                  row={row}
                  saving={saveEnv.isPending && saveEnv.variables.name === row.name.trim()}
                  onChange={(patch) =>
                    setPendingRows((prev) =>
                      prev.map((item) => (item.key === row.key ? { ...item, ...patch } : item)),
                    )
                  }
                  onSave={() => void savePending(row)}
                  onRemove={() =>
                    setPendingRows((prev) => prev.filter((item) => item.key !== row.key))
                  }
                />
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      <PasteEnvModal
        open={pasteOpen}
        onOpenChange={setPasteOpen}
        pending={saveEnv.isPending}
        onApply={applyPasted}
      />
    </div>
  );
}

function ExistingEnvRow({
  item,
  locked,
  editing,
  editValue,
  error,
  saving = false,
  removing = false,
  onStartEdit,
  onEditValue,
  onSave,
  onCancel,
  onRemove,
}: {
  item: ProjectEnvVar;
  locked: boolean;
  editing: boolean;
  editValue: string;
  error?: string;
  saving?: boolean;
  removing?: boolean;
  onStartEdit: () => void;
  onEditValue: (next: string) => void;
  onSave: () => void;
  onCancel: () => void;
  onRemove: () => void;
}) {
  return (
    <>
      <TableRow className="hover:bg-transparent">
        <TableCell className="pl-0 align-middle font-mono text-[12.5px]">{item.name}</TableCell>
        <TableCell className="align-middle">
          {editing ? (
            <Input
              value={editValue}
              aria-label={item.name}
              onChange={(event) => onEditValue(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  event.preventDefault();
                  onSave();
                } else if (event.key === "Escape") {
                  onCancel();
                }
              }}
              className="h-8 font-mono text-[12.5px]"
            />
          ) : (
            <span className="block max-w-[34ch] truncate font-mono text-[12.5px] text-muted-foreground">
              {item.value || "—"}
            </span>
          )}
        </TableCell>
        <TableCell className="pr-0 text-right align-middle">
          {!locked && (
            <div className="inline-flex items-center justify-end gap-0.5">
              {editing ? (
                <>
                  <IconButton
                    label={t("agents.project.env.save")}
                    pending={saving}
                    onClick={onSave}
                  >
                    <Check aria-hidden="true" />
                  </IconButton>
                  <IconButton
                    label={t("agents.project.env.cancel")}
                    disabled={saving}
                    onClick={onCancel}
                  >
                    <X aria-hidden="true" />
                  </IconButton>
                </>
              ) : (
                <>
                  <IconButton
                    label={t("agents.project.env.edit", { name: item.name })}
                    disabled={removing}
                    onClick={onStartEdit}
                  >
                    <Pencil aria-hidden="true" />
                  </IconButton>
                  <IconButton
                    label={t("agents.project.env.remove", { name: item.name })}
                    pending={removing}
                    onClick={onRemove}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </>
              )}
            </div>
          )}
        </TableCell>
      </TableRow>
      {error && (
        <TableRow className="border-t-0 hover:bg-transparent">
          <TableCell colSpan={3} className="pt-0 pb-2.5 pl-0 text-destructive text-xs">
            {error}
          </TableCell>
        </TableRow>
      )}
    </>
  );
}

function PendingEnvRow({
  row,
  saving = false,
  onChange,
  onSave,
  onRemove,
}: {
  row: PendingRow;
  saving?: boolean;
  onChange: (patch: Partial<PendingRow>) => void;
  onSave: () => void;
  onRemove: () => void;
}) {
  return (
    <>
      <TableRow className="hover:bg-transparent">
        <TableCell className="pl-0 align-middle">
          <Input
            value={row.name}
            placeholder={t("agents.project.env.namePlaceholder")}
            aria-label={t("agents.project.env.name")}
            aria-invalid={Boolean(row.error)}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => onChange({ name: event.target.value, error: undefined })}
            className="h-8 font-mono text-[12.5px]"
          />
        </TableCell>
        <TableCell className="align-middle">
          <Input
            value={row.value}
            placeholder={t("agents.project.env.valuePlaceholder")}
            aria-label={t("agents.project.env.value")}
            aria-invalid={Boolean(row.error)}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => onChange({ value: event.target.value, error: undefined })}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                onSave();
              }
            }}
            className="h-8 font-mono text-[12.5px]"
          />
        </TableCell>
        <TableCell className="pr-0 text-right align-middle">
          <div className="inline-flex items-center justify-end gap-0.5">
            <IconButton label={t("agents.project.env.save")} pending={saving} onClick={onSave}>
              <Check aria-hidden="true" />
            </IconButton>
            <IconButton label={t("agents.project.env.cancel")} disabled={saving} onClick={onRemove}>
              <X aria-hidden="true" />
            </IconButton>
          </div>
        </TableCell>
      </TableRow>
      {row.error && (
        <TableRow className="border-t-0 hover:bg-transparent">
          <TableCell colSpan={3} className="pt-0 pb-2.5 pl-0 text-destructive text-xs">
            {row.error}
          </TableCell>
        </TableRow>
      )}
    </>
  );
}

function PasteEnvModal({
  open,
  onOpenChange,
  pending,
  onApply,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  onApply: (raw: string) => Promise<void>;
}) {
  const [text, setText] = useState("");
  return (
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!next) setText("");
        onOpenChange(next);
      }}
      title={t("agents.project.env.pasteTitle")}
      description={t("agents.project.env.pasteHint")}
    >
      <Form
        submitLabel={t("agents.project.env.pasteApply")}
        pending={pending}
        disabled={parseDotEnv(text).length === 0}
        onSubmit={async () => {
          await onApply(text);
          setText("");
        }}
      >
        <Textarea
          value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder={"DATABASE_URL=postgres://localhost:5432/test\nNODE_ENV=test"}
          className="min-h-40 font-mono text-[12.5px]"
          autoComplete="off"
          spellCheck={false}
        />
      </Form>
    </Modal>
  );
}
