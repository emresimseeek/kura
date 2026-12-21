import { Bookmark, Trash2 } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import { useAccount } from "@/api/account";
import { useDeleteFilter, useSavedFilters, useSaveFilter } from "@/api/issues";
import type { SavedFilter } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { fold } from "@/lib/text";
import { hasFilters, type IssueFilters, readFilters, sameFilters, writeFilters } from "./filters";

interface SavedFiltersProps {
  workspaceId: string;
  projectId: string | undefined;
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
}

export function SavedFilters({ workspaceId, projectId, filters, onChange }: SavedFiltersProps) {
  const account = useAccount();
  const saved = useSavedFilters(workspaceId);
  const remove = useDeleteFilter(workspaceId);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState<SavedFilter | null>(null);

  // Statuses and types belong to a project, so a filter only fits where it was made.
  const fitting = (saved.data ?? []).filter((item) => item.project_id === (projectId ?? null));
  const current = hasFilters(filters)
    ? fitting.find((item) => sameFilters(readFilters(item.query), filters))
    : undefined;

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" className="text-muted-foreground">
            <Bookmark aria-hidden="true" />
            <span className="max-w-40 truncate">{current?.name ?? t("issues.saved.menu")}</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-60">
          <DropdownMenuLabel>{t("issues.saved.menu")}</DropdownMenuLabel>
          {saved.isError && (
            <p role="alert" className="px-1.5 py-1 text-destructive">
              {errorMessage(saved.error)}
            </p>
          )}
          {saved.data && fitting.length === 0 && (
            <p className="px-1.5 py-1 text-muted-foreground">{t("issues.saved.empty")}</p>
          )}
          {fitting.map((item) => (
            <DropdownMenuCheckboxItem
              key={item.id}
              checked={item === current}
              onSelect={() => onChange(readFilters(item.query))}
            >
              <span className="truncate">{item.name}</span>
              {item.is_shared && (
                <span className="text-muted-foreground text-xs">{t("issues.saved.shared")}</span>
              )}
            </DropdownMenuCheckboxItem>
          ))}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            disabled={!hasFilters(filters) || current !== undefined}
            onSelect={() => setSaving(true)}
          >
            <Bookmark aria-hidden="true" />
            {t("issues.saved.save")}
          </DropdownMenuItem>
          {current && current.owner_id === account.id && (
            <DropdownMenuItem variant="destructive" onSelect={() => setDeleting(current)}>
              <Trash2 aria-hidden="true" />
              {t("issues.saved.delete")}
            </DropdownMenuItem>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={saving} onOpenChange={setSaving}>
        <DialogContent>
          <SaveForm
            workspaceId={workspaceId}
            projectId={projectId}
            filters={filters}
            own={fitting.filter((item) => item.owner_id === account.id)}
            onDone={() => setSaving(false)}
          />
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title={t("issues.saved.delete")}
        description={t("issues.saved.deleteDescription", { name: deleting?.name ?? "" })}
        confirmLabel={t("issues.saved.delete")}
        onConfirm={() => deleting && remove.mutateAsync(deleting.id)}
      />
    </>
  );
}

function SaveForm({
  workspaceId,
  projectId,
  filters,
  own,
  onDone,
}: {
  workspaceId: string;
  projectId: string | undefined;
  filters: IssueFilters;
  own: SavedFilter[];
  onDone: () => void;
}) {
  const save = useSaveFilter(workspaceId);
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const [missing, setMissing] = useState(false);
  const sharedId = useId();
  const existing = own.find((item) => fold(item.name) === fold(name.trim()));

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim()) {
      setMissing(true);
      return;
    }
    const input = { name: name.trim(), query: writeFilters(filters), is_shared: shared };
    save.mutate(existing ? { id: existing.id, ...input } : { ...input, project_id: projectId }, {
      onSuccess: onDone,
    });
  };

  return (
    <form onSubmit={submit} className="grid gap-4">
      <DialogHeader>
        <DialogTitle>{t("issues.saved.save")}</DialogTitle>
        <DialogDescription>{t("issues.saved.saveDescription")}</DialogDescription>
      </DialogHeader>
      <TextField
        label={t("issues.saved.name")}
        value={name}
        autoComplete="off"
        description={existing && t("issues.saved.replaces", { name: existing.name })}
        error={missing && !name.trim() ? t("common.required") : undefined}
        onChange={(event) => setName(event.target.value)}
      />
      <div className="flex items-center gap-2">
        <Checkbox
          id={sharedId}
          checked={shared}
          onCheckedChange={(checked) => setShared(checked === true)}
        />
        <Label htmlFor={sharedId}>{t("issues.saved.share")}</Label>
      </div>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="submit" pending={save.isPending}>
          {t("issues.saved.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}
