import { ScrollText } from "lucide-react";
import { useState } from "react";
import { useAudit } from "@/api/admin";
import { EmptyState } from "@/components/empty-state";
import { TextField } from "@/components/text-field";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useDebounced } from "@/hooks/use-debounced";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { Loaded } from "../components/layout";
import { SettingsPage } from "../settings-page";

export default function AdminAuditRoute() {
  const [action, setAction] = useState("");
  const audit = useAudit(useDebounced(action.trim(), 300));
  return (
    <SettingsPage title={t("settings.page.audit")}>
      <TextField
        label={t("settings.audit.action")}
        className="mb-4 max-w-xs"
        type="search"
        value={action}
        onChange={(event) => setAction(event.target.value)}
      />
      <Loaded query={audit}>
        {(data) => {
          const entries = data.pages.flat();
          if (entries.length === 0) {
            return <EmptyState icon={ScrollText} title={t("settings.audit.empty")} />;
          }
          return (
            <>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("settings.audit.time")}</TableHead>
                    <TableHead>{t("settings.audit.actor")}</TableHead>
                    <TableHead>{t("settings.audit.actionColumn")}</TableHead>
                    <TableHead>{t("settings.audit.target")}</TableHead>
                    <TableHead>{t("settings.audit.ip")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {entries.map((entry) => (
                    <TableRow key={entry.id}>
                      <TableCell className="tabular-nums">
                        {formatDateTime(entry.created_at)}
                      </TableCell>
                      <TableCell>{entry.actor_name || t("settings.audit.system")}</TableCell>
                      <TableCell className="font-mono">{entry.action}</TableCell>
                      <TableCell>{entry.target_name || entry.target_id}</TableCell>
                      <TableCell className="tabular-nums">{entry.ip}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              {audit.hasNextPage && (
                <Button
                  variant="outline"
                  className="mt-3"
                  pending={audit.isFetchingNextPage}
                  onClick={() => void audit.fetchNextPage()}
                >
                  {t("settings.loadMore")}
                </Button>
              )}
            </>
          );
        }}
      </Loaded>
    </SettingsPage>
  );
}
