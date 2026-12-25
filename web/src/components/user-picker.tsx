import { useQuery } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { accountQuery } from "@/api/account";
import { useFindUser, useMembers } from "@/api/members";
import type { MemberUser } from "@/api/types";
import { ErrorState } from "@/components/error-state";
import { PersonName } from "@/components/person-name";
import { ListSkeleton } from "@/components/skeletons";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { UserAvatar } from "@/components/user-avatar";
import { type PopupProps, usePopup } from "@/hooks/use-popup";
import { t } from "@/i18n";
import { groupUsers, isProgramAgent, isRunnerAgent, personName } from "@/lib/person";
import { commandFilter } from "@/lib/text";
import { cn } from "@/lib/utils";

interface UserPickerProps extends PopupProps {
  workspaceId: string;
  /** A user ID, null for nobody, or undefined when it differs between several issues. */
  value: string | null | undefined;
  onChange: (userId: string | null) => void;
  /** What the person is chosen for, for example "Assignee". Read out by screen readers. */
  label: string;
  /** The text for nobody. */
  noneLabel?: string;
  allowNone?: boolean;
  /** Limits the list, for example to agents. */
  filter?: (user: MemberUser) => boolean;
  disabled?: boolean;
  id?: string;
  /** Replaces the default button. It must accept a ref and click props. */
  trigger?: ReactElement;
  className?: string;
}

export function UserPicker({
  workspaceId,
  value,
  onChange,
  label,
  noneLabel = t("common.userPicker.unassigned"),
  allowNone = true,
  filter = () => true,
  disabled,
  id,
  trigger,
  className,
  ...popup
}: UserPickerProps) {
  const { open, setOpen, instant } = usePopup(popup);
  const ownUserId = useQuery({ ...accountQuery, enabled: false }).data?.id;
  const members = useMembers(workspaceId);
  const users = (members.data ?? []).map((member) => member.user);
  const findUser = useFindUser(workspaceId);
  // Someone who left the workspace can still be chosen here, but is not offered again.
  const selected = users.find((user) => user.id === value) ?? findUser(value ?? null);
  const missing = members.isPending ? t("common.loading") : t("common.unknownUser");
  const name = value ? (selected ? personName(selected) : missing) : noneLabel;
  const visible = users.filter(
    (user) => user.id === value || (user.disabled_at === null && filter(user)),
  );
  const grouped = groupUsers(visible, ownUserId);
  const sections = [
    { key: "people", heading: t("common.group.people"), items: grouped.people },
    { key: "agents", heading: t("common.group.agents"), items: grouped.agents },
    { key: "programs", heading: t("common.group.programs"), items: grouped.programs },
  ].filter((section) => section.items.length > 0);

  const choose = (userId: string | null) => {
    onChange(userId);
    setOpen(false);
  };

  const renderItem = (user: MemberUser) => (
    <CommandItem
      key={user.id}
      value={user.id}
      keywords={[user.name, user.owner_name ?? "", user.email ?? ""]}
      data-checked={user.id === value}
      onSelect={() => choose(user.id)}
    >
      <UserAvatar user={user} size="sm" decorative />
      <PersonName user={user} />
      {user.kind === "agent" && !user.owner_name && (
        <span className="shrink-0 text-muted-foreground text-xs">
          {isRunnerAgent(user)
            ? t("common.agent")
            : isProgramAgent(user)
              ? t("common.program")
              : ""}
        </span>
      )}
    </CommandItem>
  );

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        {trigger ?? (
          <Button
            id={id}
            type="button"
            variant="outline"
            disabled={disabled}
            aria-label={`${label}: ${name}`}
            className={cn(
              "justify-start font-normal",
              !value && "text-muted-foreground",
              className,
            )}
          >
            <UserAvatar user={selected} size="sm" decorative />
            {selected ? <PersonName user={selected} /> : <span className="truncate">{name}</span>}
          </Button>
        )}
      </PopoverTrigger>
      <PopoverContent align="start" instant={instant} className="w-72 p-0" aria-label={label}>
        <Command filter={commandFilter}>
          <CommandInput
            placeholder={t("common.userPicker.search")}
            aria-label={t("common.userPicker.search")}
          />
          <CommandList>
            {members.isPending && <ListSkeleton rows={4} />}
            {members.isError && (
              <ErrorState
                error={members.error}
                onRetry={() => void members.refetch()}
                className="py-4"
              />
            )}
            {members.data && <CommandEmpty>{t("common.userPicker.empty")}</CommandEmpty>}
            {allowNone && (
              <CommandGroup>
                <CommandItem
                  value="none"
                  keywords={[noneLabel]}
                  data-checked={value === null}
                  onSelect={() => choose(null)}
                >
                  <UserAvatar user={null} size="sm" decorative />
                  {noneLabel}
                </CommandItem>
              </CommandGroup>
            )}
            {sections.map((section) => (
              <CommandGroup key={section.key} heading={section.heading}>
                {section.items.map(renderItem)}
              </CommandGroup>
            ))}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
