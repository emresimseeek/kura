import { Trash2 } from "lucide-react";
import { useState } from "react";
import { useMembers } from "@/api/members";
import { useRemoveProjectMember, useSetProjectMember, useUpdateProject } from "@/api/projects";
import type { ProjectMember, ProjectRole, Visibility } from "@/api/types";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { IconButton } from "@/components/icon-button";
import { Actions, Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { ProjectPublicSection } from "@/features/public/settings-section";
import { useProject, useWorkspace } from "@/features/shell";
import { t } from "@/i18n";
import { isProgramAgent, isRunnerAgent, personName } from "@/lib/person";
import { CopyField, Form, Modal, SelectField } from "../components/form";
import { Rows, RowText } from "../components/layout";
import { RoleChoice } from "../components/role";
import { useManage } from "../project/use-manage";
import { SettingsPage } from "../settings-page";
import { MembersOfProjectSkeleton } from "../skeletons";

const roleOptions = () =>
  (["lead", "member", "viewer"] as const).map((value) => ({
    value,
    label: t(`settings.projectRole.${value}`),
  }));

export default function ProjectAccessRoute() {
  const workspace = useWorkspace();
  const project = useProject();
  const { manage, notice } = useManage();
  const known = useMembers(workspace.id);
  const members = known.data ?? [];
  const update = useUpdateProject(project.id);
  const setRole = useSetProjectMember(project.id);
  const remove = useRemoveProjectMember(project.id);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<ProjectMember | null>(null);
  const [publishing, setPublishing] = useState(false);
  const userOf = (id: string) => members.find((member) => member.user.id === id)?.user;
  const nameOf = (id: string) => userOf(id)?.name ?? t("common.unknownUser");
  const add = manage && (
    <Button variant="outline" size="sm" onClick={() => setAdding(true)}>
      {t("settings.access.add")}
    </Button>
  );

  return (
    <SettingsPage title={t("settings.page.access")} description={notice}>
      <div className="grid gap-4">
        <SelectField
          label={t("settings.access.visibility")}
          value={project.visibility}
          disabled={!manage || update.isPending}
          options={(["workspace", "private", "public"] as const).map((value) => ({
            value,
            label: t(`settings.access.${value}`),
          }))}
          onChange={(value) => {
            if (value === "public") setPublishing(true);
            else update.mutate({ visibility: value as Visibility });
          }}
        />
        {project.visibility === "public" && (
          <CopyField
            label={t("settings.access.publicLink")}
            value={`${window.location.origin}/public/${project.id}`}
          />
        )}
      </div>
      {manage && project.archived_at === null && <ProjectPublicSection project={project} />}
      <Section title={t("settings.access.members")} actions={add}>
        {known.isPending ? (
          <MembersOfProjectSkeleton />
        ) : (
          <Rows
            items={project.members}
            rowKey={(member) => member.user_id}
            empty={{ title: t("settings.access.noMembers") }}
          >
            {(member) => {
              const user = userOf(member.user_id);
              const kind =
                user && isRunnerAgent(user)
                  ? t("common.agent")
                  : user && isProgramAgent(user)
                    ? t("common.program")
                    : undefined;
              return (
                <>
                  <UserAvatar user={user} size="sm" decorative />
                  <RowText title={nameOf(member.user_id)} meta={kind} />
                  {manage ? (
                    <Actions className="text-muted-foreground">
                      <RoleChoice
                        label={t("settings.members.roleFor", { name: nameOf(member.user_id) })}
                        value={member.role}
                        options={roleOptions()}
                        onChange={(role) =>
                          setRole.mutate({ userId: member.user_id, role: role as ProjectRole })
                        }
                      />
                      <IconButton
                        label={t("settings.removeItem", { name: nameOf(member.user_id) })}
                        onClick={() => setRemoving(member)}
                      >
                        <Trash2 aria-hidden="true" />
                      </IconButton>
                    </Actions>
                  ) : (
                    <span className="text-muted-foreground">
                      {t(`settings.projectRole.${member.role}`)}
                    </span>
                  )}
                </>
              );
            }}
          </Rows>
        )}
      </Section>
      <Modal open={adding} onOpenChange={setAdding} title={t("settings.access.add")}>
        <AddForm onDone={() => setAdding(false)} />
      </Modal>
      <ConfirmDialog
        open={publishing}
        onOpenChange={setPublishing}
        title={t("settings.access.public")}
        description={t("settings.access.publicLink")}
        confirmLabel={t("common.save")}
        destructive={false}
        onConfirm={() => update.mutateAsync({ visibility: "public" })}
      />
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={() => setRemoving(null)}
        title={t("settings.members.removeTitle", { name: nameOf(removing?.user_id ?? "") })}
        description={t("settings.access.removeHint")}
        confirmLabel={t("settings.remove")}
        onConfirm={() => remove.mutateAsync(removing?.user_id ?? "")}
      />
    </SettingsPage>
  );
}

function AddForm({ onDone }: { onDone: () => void }) {
  const project = useProject();
  const members = useMembers(useWorkspace().id).data ?? [];
  const setRole = useSetProjectMember(project.id);
  const others = members.filter(
    // The programs of an agent go where the agent goes.
    (member) =>
      !member.user.program_of && !project.members.some((item) => item.user_id === member.user.id),
  );
  const [userId, setUserId] = useState("");
  const [role, setSelected] = useState<ProjectRole>("member");
  return (
    <Form
      onSubmit={async () => {
        await setRole.mutateAsync({ userId, role });
        onDone();
      }}
      submitLabel={t("settings.access.add")}
      pending={setRole.isPending}
      disabled={!userId}
    >
      <SelectField
        label={t("settings.access.person")}
        value={userId}
        onChange={setUserId}
        options={[
          { value: "", label: t("common.none") },
          ...others.map((member) => ({
            value: member.user.id,
            label: isRunnerAgent(member.user)
              ? `${personName(member.user)} · ${t("common.agent")}`
              : isProgramAgent(member.user)
                ? `${personName(member.user)} · ${t("common.program")}`
                : personName(member.user),
          })),
        ]}
      />
      <SelectField
        label={t("settings.role")}
        value={role}
        options={roleOptions()}
        onChange={(value) => setSelected(value as ProjectRole)}
      />
    </Form>
  );
}
