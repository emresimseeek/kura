import { useQueries } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { membersQuery } from "@/api/members";
import { useWorkspaces } from "@/api/workspaces";
import { ErrorState } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { NotFound } from "../not-found";

/** Where a mention of a person leads. */
export default function UserRoute() {
  const { id } = useParams({ strict: false });
  const workspaces = useWorkspaces();
  const members = useQueries({
    queries: (workspaces.data ?? []).map((workspace) => membersQuery(workspace.id)),
  });

  const people = members.flatMap((query) => query.data ?? []).map((member) => member.user);
  const user = people.find((person) => person.id === id);
  const owner = people.find((person) => person.id === user?.owner_id);
  const failed = workspaces.isError ? workspaces : members.find((query) => query.isError);

  if (!user) {
    if (workspaces.isPending || members.some((query) => query.isPending)) return <TextSkeleton />;
    if (failed) return <ErrorState error={failed.error} onRetry={() => void failed.refetch()} />;
    return <NotFound />;
  }

  return (
    <main className="mx-auto flex max-w-sm flex-col items-center gap-3 px-4 py-20 text-center">
      <UserAvatar user={user} size="xl" decorative />
      <h1 className="font-semibold text-lg tracking-tight">{user.name}</h1>
      <Badge variant="outline">
        {user.kind === "human" && t("common.user.person")}
        {user.kind === "agent" &&
          (owner ? t("common.user.agentOf", { name: owner.name }) : t("common.agent"))}
      </Badge>
      {user.email && (
        <a
          href={`mailto:${user.email}`}
          className="text-muted-foreground underline-offset-4 hover:underline"
        >
          {user.email}
        </a>
      )}
      <Button asChild variant="outline" size="sm" className="mt-3">
        <Link to="/">{t("common.notFound.home")}</Link>
      </Button>
    </main>
  );
}
