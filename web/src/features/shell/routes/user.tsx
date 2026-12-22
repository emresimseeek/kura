import { useQueries } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { membersQuery, peopleQuery } from "@/api/members";
import { useWorkspaces } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { t } from "@/i18n";
import { NotFound } from "../not-found";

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
  useDocumentTitle(user?.name ?? "");

  if (!user) {
    if (workspaces.isPending || people.some((query) => query.isPending)) return <TextSkeleton />;
    if (failed) return <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />;
    return <NotFound />;
  }

  return (
    <main className="mx-auto flex max-w-sm flex-col items-start gap-3 px-(--gutter) py-20">
      <UserAvatar user={user} size="xl" decorative />
      <h1 className="font-semibold text-lg tracking-tight">{user.name}</h1>
      <Badge variant="outline">
        {user.kind === "human" && t("common.user.person")}
        {user.kind === "agent" &&
          (owner ? t("common.user.agentOf", { name: owner.name }) : t("common.agent"))}
      </Badge>
      {email && (
        <a
          href={`mailto:${email}`}
          className="text-muted-foreground underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground"
        >
          {email}
        </a>
      )}
      <Button asChild variant="outline" size="sm" className="mt-3">
        <Link to="/">{t("common.notFound.home")}</Link>
      </Button>
    </main>
  );
}
