import { Building2 } from "lucide-react";
import { useState } from "react";
import { useSignOut } from "@/api/account";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { CreateWorkspaceDialog } from "../create-dialogs";

/** Only seen without a workspace. With one, "/" leads to the workspace that was open last. */
export default function Start() {
  const [creating, setCreating] = useState(false);
  const signOut = useSignOut();
  return (
    <main className="flex min-h-full items-center justify-center">
      <EmptyState
        icon={Building2}
        title={t("common.workspace.emptyTitle")}
        description={t("common.workspace.emptyDescription")}
        action={
          <>
            <Button size="sm" onClick={() => setCreating(true)}>
              {t("common.workspace.new")}
            </Button>
            <Button
              size="sm"
              variant="outline"
              pending={signOut.isPending}
              onClick={() => signOut.mutate()}
            >
              {t("common.user.signOut")}
            </Button>
          </>
        }
      />
      <CreateWorkspaceDialog open={creating} onOpenChange={setCreating} />
    </main>
  );
}
