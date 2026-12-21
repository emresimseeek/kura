import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { accountQuery, useSignOut } from "@/api/account";
import { api } from "@/api/client";
import { keys } from "@/api/keys";
import type { Account, InvitationPreview, Workspace } from "@/api/types";
import { useAction } from "@/api/use-action";
import { ErrorState, FormError } from "@/components/error-state";
import { TextSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { formatDateTime } from "@/lib/format";
import { ProviderButtons } from "../providers";
import { RegisterForm } from "../register-form";
import { AuthShell, BackToSignIn } from "../shell";

export default function InviteRoute() {
  const { token = "" } = useParams({ strict: false });
  const preview = useQuery({
    queryKey: keys.invitation(token),
    queryFn: ({ signal }) => api.get<InvitationPreview>(`/invitations/${token}`, undefined, signal),
  });
  // Without a session this fails, which here only means "not signed in".
  const account = useQuery({ ...accountQuery, retry: false });

  if (preview.isError) {
    return (
      <AuthShell title={t("auth.invite.title")}>
        <ErrorState error={preview.error} />
        <BackToSignIn />
      </AuthShell>
    );
  }
  if (!preview.data || account.isPending) return <TextSkeleton />;
  const invitation = preview.data;
  return (
    <AuthShell
      title={t("auth.invite.title")}
      description={t("auth.invite.description", {
        name: invitation.invited_by_name || t("common.unknownUser"),
        workspace: invitation.workspace_name,
        role: t(`common.role.${invitation.role}`),
      })}
    >
      <Answer token={token} invitation={invitation} account={account.data} />
      <p className="text-center text-muted-foreground text-xs">
        {t("auth.invite.expires", { date: formatDateTime(invitation.expires_at) })}
      </p>
    </AuthShell>
  );
}

function Answer({
  token,
  invitation,
  account,
}: {
  token: string;
  invitation: InvitationPreview;
  account: Account | undefined;
}) {
  const navigate = useNavigate();
  const signOut = useSignOut();
  const accept = useAction(
    () => api.post<Workspace>(`/invitations/${token}/accept`),
    [keys.workspaces],
  );
  const here = `/invite/${token}`;

  if (account) {
    const matches = account.email?.toLowerCase() === invitation.email.toLowerCase();
    const join = async () => {
      try {
        const workspace = await accept.mutateAsync();
        await navigate({ to: "/w/$slug", params: { slug: workspace.slug } });
      } catch {
        // Shown below from accept.error.
      }
    };
    return (
      <div className="grid gap-3">
        {!matches && (
          <p className="text-center">
            {t("auth.invite.otherAccount", {
              email: account.email ?? account.name,
              invited: invitation.email,
            })}
          </p>
        )}
        <FormError error={accept.error} />
        {matches ? (
          <Button pending={accept.isPending} onClick={() => void join()}>
            {t("auth.invite.accept")}
          </Button>
        ) : (
          <Button variant="outline" pending={signOut.isPending} onClick={() => signOut.mutate()}>
            {t("auth.invite.signOut")}
          </Button>
        )}
      </div>
    );
  }
  return (
    <>
      {invitation.has_account ? (
        <Button asChild>
          <Link to="/sign-in" search={{ redirect: here }}>
            {t("auth.invite.signIn")}
          </Link>
        </Button>
      ) : (
        <RegisterForm invite={token} email={invitation.email} submitLabel={t("auth.invite.join")} />
      )}
      <ProviderButtons invite={token} />
    </>
  );
}
