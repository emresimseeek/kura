import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { KeyRound, Plus } from "lucide-react";
import { useState } from "react";
import { useApiKeys } from "@/api/account";
import { Choice } from "@/components/choice";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { AgentsHint } from "../components/agents-hint";
import { type KeyGroup, KeyGroupList } from "../components/api-keys";
import { CheckRow } from "../components/form";
import { NewKeyDialog } from "../components/key-form";
import { OwnerName, ownerName, useKeyOwners, useKeyOwnersState } from "../components/key-parts";
import { Loaded, RowText, rowClass } from "../components/layout";
import { SettingsPage } from "../settings-page";
import { KeysSkeleton } from "../skeletons";

const often = 30_000;

/** All keys of the signed-in person and of their agents. */
export default function ApiKeysRoute() {
  const { of = "" } = useSearch({ strict: false }) as { of?: string };
  const navigate = useNavigate();
  const keys = useApiKeys(often);
  const owners = useKeyOwners();
  const ownersState = useKeyOwnersState();
  const [creating, setCreating] = useState(false);
  const [withRevoked, setWithRevoked] = useState(false);
  const owner = owners.find((item) => item.id === of);
  const unresolvedOwner = Boolean(of) && !owner;
  const ownersWaiting = ownersState.pending || (unresolvedOwner && ownersState.fetching);
  const ownersFailed = unresolvedOwner && ownersState.isError;

  return (
    <SettingsPage
      fill
      title={t("settings.page.apiKeys")}
      howTo="apiKeys"
      description={
        <div className="grid gap-1">
          <p>
            {t("settings.keys.connectLine")}{" "}
            <Link
              to="/settings/connect"
              className="rounded-sm underline underline-offset-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {t("settings.keys.connectLink")}
            </Link>
          </p>
          <div>
            <AgentsHint />
          </div>
        </div>
      }
      actions={
        <Button disabled={ownersWaiting || ownersFailed} onClick={() => setCreating(true)}>
          <Plus aria-hidden="true" className="bar-icon" />
          {t("settings.keys.create")}
        </Button>
      }
    >
      {ownersFailed ? (
        <ErrorState
          error={ownersState.error}
          onRetry={ownersState.retry}
          retrying={ownersState.fetching}
        />
      ) : (
        <Loaded
          // The choice of an owner above the table would push it down later.
          query={{ ...keys, data: ownersWaiting ? undefined : keys.data }}
          skeleton={<KeysSkeleton />}
        >
          {(data) => {
            const ofOwner = data.filter((key) => !owner || key.user_id === owner.id);
            const revoked = ofOwner.filter((key) => key.revoked_at !== null);
            const shown = ofOwner.filter((key) => key.revoked_at === null);
            if (withRevoked) shown.push(...revoked);
            return (
              <div className="flex min-h-0 grow flex-col gap-4">
                {(owners.length > 1 || revoked.length > 0) && (
                  <div className="flex min-h-8 shrink-0 flex-wrap items-center gap-x-4 gap-y-2">
                    {owners.length > 1 && (
                      <Choice
                        label={t("keys.show")}
                        className="w-60 @max-xl:w-full"
                        value={owner?.id ?? ""}
                        options={[
                          { value: "", label: t("keys.everyone") },
                          ...owners.map((item) => ({
                            value: item.id,
                            label: <OwnerName owner={item} />,
                          })),
                        ]}
                        onChange={(next) =>
                          void navigate({
                            to: "/settings/api-keys",
                            search: { of: next || undefined },
                            replace: true,
                          })
                        }
                      />
                    )}
                    {revoked.length > 0 && (
                      <CheckRow
                        label={t("keys.revokedToo", { count: revoked.length })}
                        checked={withRevoked}
                        onChange={setWithRevoked}
                      />
                    )}
                  </div>
                )}
                {shown.length > 0 ? (
                  <KeyGroupList
                    label={t("settings.page.apiKeys")}
                    groups={(() => {
                      const known = new Set(owners.map((item) => item.id));
                      const groups: KeyGroup[] = [];
                      for (const item of owners) {
                        const itemKeys = shown.filter((key) => key.user_id === item.id);
                        if (itemKeys.length === 0) continue;
                        groups.push({
                          id: item.id,
                          keys: itemKeys,
                          header: (
                            <div className={rowClass}>
                              <UserAvatar user={item} size="sm" decorative />
                              <RowText title={ownerName(item)} />
                            </div>
                          ),
                        });
                      }
                      const rest = shown.filter((key) => !known.has(key.user_id));
                      if (rest.length > 0) {
                        groups.push({
                          id: "other",
                          keys: rest,
                          header: (
                            <div className={rowClass}>
                              <UserAvatar user={undefined} size="sm" decorative />
                              <RowText title={t("common.agent")} />
                            </div>
                          ),
                        });
                      }
                      return groups;
                    })()}
                  />
                ) : (
                  <EmptyState
                    icon={KeyRound}
                    title={t("settings.keys.empty")}
                    description={t("settings.keys.emptyHint")}
                    action={
                      <Button variant="outline" onClick={() => setCreating(true)}>
                        {owner?.kind === "agent"
                          ? t("keys.createFor", { name: personName(owner) })
                          : t("settings.keys.create")}
                      </Button>
                    }
                  />
                )}
              </div>
            );
          }}
        </Loaded>
      )}
      <NewKeyDialog
        open={creating}
        owners={owners}
        ownerId={owner?.id}
        onClose={() => setCreating(false)}
      />
    </SettingsPage>
  );
}
