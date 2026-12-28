import { Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import {
  useAddProjectLeakAllow,
  useDeleteProjectLeakAllow,
  useProjectLeakAllows,
} from "@/api/runners";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";

/** Manage repository-relative paths or globs exempt from the commit secret guard. */
export function LeakAllowsSection({ projectId, locked }: { projectId: string; locked: boolean }) {
  const allowsQuery = useProjectLeakAllows(projectId, !locked);
  const addAllow = useAddProjectLeakAllow(projectId);
  const deleteAllow = useDeleteProjectLeakAllow(projectId);

  const [pattern, setPattern] = useState("");
  const [error, setError] = useState<string | null>(null);

  const items = allowsQuery.data ?? [];

  const handleAdd = async (event: React.FormEvent) => {
    event.preventDefault();
    const clean = pattern.trim();
    if (!clean) return;
    setError(null);
    try {
      await addAllow.mutateAsync(clean);
      setPattern("");
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  const handleRemove = async (id: string) => {
    setError(null);
    try {
      await deleteAllow.mutateAsync(id);
    } catch (err) {
      setError(errorMessage(err));
    }
  };

  return (
    <div className="grid gap-3 pt-1">
      <div className="min-w-0">
        <h3 className="font-medium text-sm">{t("agents.project.leakAllows.title")}</h3>
        <p className="text-muted-foreground text-xs">{t("agents.project.leakAllows.hint")}</p>
      </div>

      {!locked && (
        <form onSubmit={(e) => void handleAdd(e)} className="flex flex-wrap items-start gap-2">
          <Input
            value={pattern}
            onChange={(e) => setPattern(e.target.value)}
            placeholder={t("agents.project.leakAllows.placeholder")}
            aria-label={t("agents.project.leakAllows.pattern")}
            className="h-9 min-w-[200px] max-w-sm flex-1 font-mono text-[12.5px]"
          />
          <Button
            type="submit"
            variant="outline"
            size="sm"
            className="h-9"
            pending={addAllow.isPending}
            disabled={!pattern.trim()}
          >
            <Plus aria-hidden="true" />
            {t("agents.project.leakAllows.add")}
          </Button>
        </form>
      )}

      {error && <p className="text-[var(--tag-red)] text-xs">{error}</p>}

      {locked ? null : items.length === 0 ? (
        <p className="text-muted-foreground text-[13px]">{t("agents.project.leakAllows.empty")}</p>
      ) : (
        <ul className="divide-y border-t">
          {items.map((item) => (
            <li key={item.id} className="flex min-h-10 items-center gap-3 py-1.5 text-[13px]">
              <code className="min-w-0 flex-1 truncate font-mono text-[12.5px]">
                {item.pattern}
              </code>
              <IconButton
                label={t("agents.project.leakAllows.remove", { pattern: item.pattern })}
                edge="end"
                pending={deleteAllow.isPending && deleteAllow.variables === item.id}
                onClick={() => void handleRemove(item.id)}
              >
                <Trash2 aria-hidden="true" />
              </IconButton>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
