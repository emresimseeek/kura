import { Link, useNavigate } from "@tanstack/react-router";
import { Building2 } from "lucide-react";
import { useState } from "react";
import { useAnswerInvitation, useOwnInvitations, useSignOut } from "@/api/account";
import type { OwnInvitation } from "@/api/types";
import { useCanCreateWorkspace } from "@/api/workspaces";
import { EmptyState } from "@/components/empty-state";
import { FormError } from "@/components/error-state";
import { ScrollArea } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { CreateWorkspaceDialog } from "../create-dialogs";

/** Only seen without a workspace. With one, "/" leads to the workspace that was open last. */
export default function Start() {
  const [creating, setCreating] = useState(false);
  const signOut = useSignOut();
  const canCreate = useCanCreateWorkspace();
  const invitations = useOwnInvitations().data ?? [];
  useDocumentTitle("");

  return (
    <main className="flex h-full flex-col">
      <ScrollArea tabIndex={-1}>
        <div className="m-auto flex w-full max-w-lg flex-col px-(--gutter) py-12">
          <EmptyState
            icon={Building2}
            title={t("common.workspace.emptyTitle")}
            description={t(
              canCreate ? "common.workspace.emptyDescription" : "common.workspace.emptyInviteOnly",
            )}
            className="px-0 py-6"
            action={
              <>
                {canCreate && (
                  <Button onClick={() => setCreating(true)}>{t("common.workspace.new")}</Button>
                )}
                <Button asChild variant="outline">
                  <Link to="/settings/profile">{t("common.user.settings")}</Link>
                </Button>
                <Button
                  variant="outline"
                  pending={signOut.isPending}
                  onClick={() => signOut.mutate()}
                >
                  {t("common.user.signOut")}
                </Button>
              </>
            }
          />
          {invitations.length > 0 && <Invitations invitations={invitations} />}
        </div>
      </ScrollArea>
      <CreateWorkspaceDialog open={creating} onOpenChange={setCreating} />
    </main>
  );
}

function Invitations({ invitations }: { invitations: OwnInvitation[] }) {
  const navigate = useNavigate();
  const answer = useAnswerInvitation();

  const accept = async (id: string) => {
    try {
      const workspace = await answer.mutateAsync({ id, accept: true });
      if (workspace) await navigate({ to: "/w/$slug", params: { slug: workspace.slug } });
    } catch {
      // Shown below from answer.error.
    }
  };
  const pending = (id: string, accepted: boolean) =>
    answer.isPending && answer.variables.id === id && answer.variables.accept === accepted;

  return (
    <section>
      <h2 className="mb-2 font-medium">{t("settings.profile.invitations")}</h2>
      <ul className="divide-y border-y">
        {invitations.map(({ id, workspace_name, role, invited_by_name }) => (
          <li key={id} className="flex flex-wrap items-center gap-2 py-2">
            <div className="min-w-0 flex-1">
              <p className="truncate font-medium">{workspace_name}</p>
              <p className="truncate text-muted-foreground text-xs">
                {t("settings.profile.invitedBy", {
                  role: t(`common.role.${role}`),
                  name: invited_by_name || t("common.unknownUser"),
                })}
              </p>
            </div>
            <Button
              variant="outline"
              disabled={answer.isPending}
              pending={pending(id, true)}
              onClick={() => void accept(id)}
            >
              {t("settings.profile.accept")}
            </Button>
            <Button
              variant="ghost"
              disabled={answer.isPending}
              pending={pending(id, false)}
              onClick={() => answer.mutate({ id, accept: false })}
            >
              {t("settings.profile.decline")}
            </Button>
          </li>
        ))}
      </ul>
      <FormError error={answer.error} />
    </section>
  );
}
