import { useQueries } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { membersQuery, peopleQuery } from "@/api/members";
import { useWorkspaces } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { AuthShell, linkClass } from "@/features/auth/shell";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { NotFound } from "../not-found";
import { PendingScreen } from "../pending";

/** Where a mention of a person leads. Former members are found too. */
export default function UserRoute() {
  const { id } = useParams({ strict: false });
  const workspaces = useWorkspaces();
  const ids = (workspaces.data ?? []).map((workspace) => workspace.id);
  const people = useQueries({ queries: ids.map((workspaceId) => peopleQuery(workspaceId)) });
  const members = useQueries({ queries: ids.map((workspaceId) => membersQuery(workspaceId)) });

  const everyone = people.flatMap((query) => query.data ?? []);
  const user = everyone.find((person) => person.id === id);
  // The same person can be listed in several workspaces, with an email in only some of them.
  const accounts = members
    .flatMap((query) => query.data ?? [])
    .map((member) => member.user)
    .filter((account) => account.id === id);
  const email = accounts.find((account) => account.email)?.email;
  const owner = everyone.find((person) => person.id === accounts[0]?.owner_id);
  const failed = workspaces.isError ? workspaces : people.find((query) => query.isError);
  useDocumentTitle(user ? personName(user) : "");

  if (!user) {
    if (workspaces.isPending || people.some((query) => query.isPending)) return <PendingScreen />;
    if (failed) return <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />;
    return <NotFound />;
  }

  const kind =
    user.kind === "human"
      ? t("common.user.person")
      : owner
        ? t("common.user.agentOf", { name: owner.name })
        : t("common.agent");
  return (
    <AuthShell
      picture={<UserAvatar user={user} size="xl" decorative className="mx-auto" />}
      title={user.name}
      description={kind}
    >
      {email && (
        <p className="text-center">
          <a href={`mailto:${email}`} className={linkClass}>
            {email}
          </a>
        </p>
      )}
      <Button asChild variant="outline">
        <Link to="/">{t("common.notFound.home")}</Link>
      </Button>
    </AuthShell>
  );
}
