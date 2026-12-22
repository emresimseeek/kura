import { Bookmark, Pencil, Pin, PinOff, Trash2 } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import { useAccount } from "@/api/account";
import {
  mostPinned,
  useDeleteFilter,
  usePinFilter,
  usePinnedFilters,
  useSavedFilters,
  useSaveFilter,
  useUnpinFilter,
} from "@/api/issues";
import { limits } from "@/api/limits";
import { useWorkspaceAccess } from "@/api/members";
import { canManageProject, useProjectDetail } from "@/api/projects";
import type { SavedFilter } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { FormError } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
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
import { useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { fold } from "@/lib/text";
import { hasFilters, type IssueFilters, isSaved, readFilters, writeFilters } from "./filters";
import { savedLabelClass } from "./toolbar-classes";

interface SavedFiltersProps {
  workspaceId: string;
  projectId: string | undefined;
  filters: IssueFilters;
  /** What the screen adds to them. */
  added?: IssueFilters;
  onChange: (next: IssueFilters) => void;
  /** Only the icon. */
  quiet?: boolean;
}

export function SavedFilters({
  workspaceId,
  projectId,
  filters,
  added = {},
  onChange,
  quiet = false,
}: SavedFiltersProps) {
  const account = useAccount();
  const saved = useSavedFilters(workspaceId);
  const remove = useDeleteFilter(workspaceId);
  const pins = usePinnedFilters(workspaceId).data ?? [];
  const pin = usePinFilter(workspaceId);
  const unpin = useUnpinFilter(workspaceId);
  const workspaceAccess = useWorkspaceAccess(useWorkspace());
  const project = useProjectDetail(projectId).data;
  const [saving, setSaving] = useState<"new" | SavedFilter | null>(null);
  const [deleting, setDeleting] = useState<SavedFilter | null>(null);

  // Statuses and types belong to a project, so a filter only fits where it was made.
  const whole = { ...filters, ...added };
  const written = writeFilters(added);
  const fits = (item: SavedFilter) =>
    item.project_id === (projectId ?? null) &&
    Object.entries(written).every(([name, value]) => (item.query[name] ?? value) === value);
  const fitting = (saved.data ?? []).filter(fits);
  const current = hasFilters(filters)
    ? fitting.find((item) => isSaved({ query: { ...item.query, ...written } }, whole))
    : undefined;
  const pinned = pins.some((item) => item.id === current?.id);
  const own = current?.owner_id === account.id;
  // Whoever manages the place can also remove what others shared there.
  const manages = projectId ? project && canManageProject(project) : workspaceAccess.manage;

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          {quiet ? (
            <IconButton size="icon" label={current?.name ?? t("issues.saved.menu")}>
              <Bookmark aria-hidden="true" className={current && "fill-current"} />
            </IconButton>
          ) : (
            <Button variant="ghost" className="text-muted-foreground">
              <Bookmark aria-hidden="true" />
              <span className={savedLabelClass}>{current?.name ?? t("issues.saved.menu")}</span>
            </Button>
          )}
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60">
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
            onSelect={() => setSaving("new")}
          >
            <Bookmark aria-hidden="true" />
            {t("issues.saved.save")}
          </DropdownMenuItem>
          {current && (
            <DropdownMenuItem
              disabled={!pinned && pins.length >= mostPinned}
              onSelect={() => (pinned ? unpin.mutate(current.id) : pin.mutate({ id: current.id }))}
            >
              {pinned ? <PinOff aria-hidden="true" /> : <Pin aria-hidden="true" />}
              {t(pinned ? "issues.pinned.remove" : "issues.pinned.add")}
              {!pinned && pins.length >= mostPinned && (
                <span className="ml-auto text-xs">
                  {t("issues.pinned.full", { count: mostPinned })}
                </span>
              )}
            </DropdownMenuItem>
          )}
          {current && own && (
            <DropdownMenuItem onSelect={() => setSaving(current)}>
              <Pencil aria-hidden="true" />
              {t("issues.saved.edit")}
            </DropdownMenuItem>
          )}
          {current && (own || manages) && (
            <DropdownMenuItem variant="destructive" onSelect={() => setDeleting(current)}>
              <Trash2 aria-hidden="true" />
              {t("issues.saved.delete")}
            </DropdownMenuItem>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={saving !== null} onOpenChange={(open) => !open && setSaving(null)}>
        <DialogContent>
          <SaveForm
            workspaceId={workspaceId}
            projectId={projectId}
            filters={whole}
            edited={saving === "new" ? null : saving}
            own={fitting.filter((item) => item.owner_id === account.id)}
            onDone={() => setSaving(null)}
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
  edited,
  own,
  onDone,
}: {
  workspaceId: string;
  projectId: string | undefined;
  filters: IssueFilters;
  /** The filter whose name and sharing change, or null to save the current filters. */
  edited: SavedFilter | null;
  own: SavedFilter[];
  onDone: () => void;
}) {
  const save = useSaveFilter(workspaceId);
  const [name, setName] = useState(edited?.name ?? "");
  const [chosen, setShared] = useState<boolean>();
  const [missing, setMissing] = useState(false);
  const sharedId = useId();
  const existing = edited ?? own.find((item) => fold(item.name) === fold(name.trim()));
  const shared = chosen ?? existing?.is_shared ?? false;
  const title = t(edited ? "issues.saved.edit" : "issues.saved.save");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim()) {
      setMissing(true);
      return;
    }
    save.mutate(
      {
        name: name.trim(),
        is_shared: shared,
        ...(!edited && { query: writeFilters(filters) }),
        ...(existing ? { id: existing.id } : { project_id: projectId }),
      },
      { onSuccess: onDone },
    );
  };

  return (
    <form onSubmit={submit} className="contents">
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>
          {t(edited ? "issues.saved.editDescription" : "issues.saved.saveDescription")}
        </DialogDescription>
      </DialogHeader>
      <DialogBody>
        <TextField
          label={t("issues.saved.name")}
          maxLength={limits.name}
          value={name}
          autoComplete="off"
          description={!edited && existing && t("issues.saved.replaces", { name: existing.name })}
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
      </DialogBody>
      <FormError error={save.error} />
      <DialogFooter>
        <Button type="submit" pending={save.isPending}>
          {edited ? t("common.save") : title}
        </Button>
      </DialogFooter>
    </form>
  );
}
