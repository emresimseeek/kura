import { useState } from "react";
import { useSetTransitions } from "@/api/projects";
import type { TransitionInput } from "@/api/types";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useProject } from "@/features/shell";
import { t } from "@/i18n";
import { Picker } from "../components/form";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";

type Role = TransitionInput["min_role"];
const cellKey = (from: string, to: string) => `${from}>${to}`;

export default function ProjectTransitionsRoute() {
  const project = useProject();
  const { manage, notice } = useManage();
  const save = useSetTransitions(project.id);
  const saved = () =>
    new Map<string, Role>(
      project.transitions.map((item) => [
        cellKey(item.from_status_id ?? "", item.to_status_id),
        item.min_role,
      ]),
    );
  const [draft, setDraft] = useState<Map<string, Role> | null>(null);
  const cells = draft ?? saved();
  // "" stands for any status.
  const sources = [{ id: "", name: t("settings.transitions.any") }, ...project.statuses];

  const choose = (key: string, role: string) => {
    const next = new Map(cells);
    if (role) next.set(key, role as Role);
    else next.delete(key);
    setDraft(next);
  };
  const submit = () => {
    const list = sources.flatMap((from) =>
      project.statuses.flatMap((to) => {
        const role = cells.get(cellKey(from.id, to.id));
        return role && from.id !== to.id
          ? [{ from_status_id: from.id || null, to_status_id: to.id, min_role: role }]
          : [];
      }),
    );
    save.mutate(list, { onSuccess: () => setDraft(null) });
  };

  return (
    <SettingsPage
      title={t("settings.page.transitions")}
      description={notice ?? t("settings.transitions.hint")}
    >
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead scope="col">{t("settings.transitions.from")}</TableHead>
            {project.statuses.map((status) => (
              <TableHead key={status.id} scope="col">
                {status.name}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {sources.map((from) => (
            <TableRow key={from.id}>
              <TableHead scope="row">{from.name}</TableHead>
              {project.statuses.map((to) => (
                <TableCell key={to.id}>
                  {from.id !== to.id && (
                    <Picker
                      aria-label={t("settings.transitions.cell", { from: from.name, to: to.name })}
                      value={cells.get(cellKey(from.id, to.id)) ?? ""}
                      disabled={!manage}
                      options={[
                        { value: "", label: t("settings.transitions.none") },
                        { value: "member", label: t("settings.transitions.member") },
                        { value: "admin", label: t("settings.transitions.admin") },
                      ]}
                      onChange={(role) => choose(cellKey(from.id, to.id), role)}
                    />
                  )}
                </TableCell>
              ))}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {manage && (
        <div className="mt-4 flex flex-wrap gap-2">
          <Button disabled={!draft} pending={save.isPending} onClick={submit}>
            {t("settings.transitions.save")}
          </Button>
          <Button variant="outline" disabled={cells.size === 0} onClick={() => setDraft(new Map())}>
            {t("settings.transitions.clear")}
          </Button>
        </div>
      )}
    </SettingsPage>
  );
}
