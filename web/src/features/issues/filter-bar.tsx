import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import type { IssueFilters } from "./filters";

interface IssueFilterBarProps {
  workspaceId: string;
  /** Leave it out on screens that show several projects. */
  projectId?: string;
  filters: IssueFilters;
  onChange: (next: IssueFilters) => void;
}

export function IssueFilterBar({ filters, onChange }: IssueFilterBarProps) {
  return (
    <Input
      type="search"
      className="max-w-56"
      aria-label={t("issues.filter.label")}
      placeholder={t("issues.filter.label")}
      value={filters.q ?? ""}
      onChange={(event) => onChange({ ...filters, q: event.target.value || undefined })}
    />
  );
}
