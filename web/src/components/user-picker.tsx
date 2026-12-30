import { useQuery } from "@tanstack/react-query";
import { CircleSlash } from "lucide-react";
import type { ReactElement, ReactNode } from "react";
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

interface ExtraUserOption {
  value: string;
  label: string;
  icon?: ReactNode;
}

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
  /** Additional special choices shown above users (such as "Unassigned" alongside "No change"). */
  extraOptions?: readonly ExtraUserOption[];
  /** Currently selected extra option value, if any. */
  extraValue?: string | null;
  onSelectExtra?: (value: string) => void;
  /** Limits the list, for example to agents. */
  filter?: (user: MemberUser) => boolean;
  disabled?: boolean;
  id?: string;
  /** Replaces the default button. It must accept a ref and click props. */
  trigger?: ReactElement;
  className?: string;
}

function UserPickerList({
  workspaceId,
  selectedValues,
  noneLabel,
  allowNone,
  noneSelected,
  onSelectNone,
  extraOptions,
  extraSelected,
  onSelectExtra,
  filter = () => true,
  onToggleUser,
}: {
  workspaceId: string;
  selectedValues: readonly string[];
  noneLabel: string;
  allowNone: boolean;
  noneSelected: boolean;
  onSelectNone: () => void;
  extraOptions?: readonly ExtraUserOption[];
  extraSelected?: readonly string[];
  onSelectExtra?: (value: string) => void;
  filter?: (user: MemberUser) => boolean;
  onToggleUser: (userId: string) => void;
}) {
  const ownUserId = useQuery({ ...accountQuery, enabled: false }).data?.id;
  const members = useMembers(workspaceId);
  const users = (members.data ?? []).map((member) => member.user);
  const selectedSet = new Set(selectedValues);
  // Someone who left or was disabled stays visible when already selected, but is not offered again.
  const visible = users.filter(
    (user) => selectedSet.has(user.id) || (user.disabled_at === null && filter(user)),
  );
  const grouped = groupUsers(visible, ownUserId);
  const sections = [
    { key: "people", heading: t("common.group.people"), items: grouped.people },
    { key: "agents", heading: t("common.group.agents"), items: grouped.agents },
    { key: "programs", heading: t("common.group.programs"), items: grouped.programs },
  ].filter((section) => section.items.length > 0);

  const renderItem = (user: MemberUser) => {
    const checked = selectedSet.has(user.id);
    return (
      <CommandItem
        key={user.id}
        value={user.id}
        keywords={[user.name, user.owner_name ?? "", user.email ?? ""]}
        data-checked={checked}
        onSelect={() => onToggleUser(user.id)}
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
  };

  return (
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
        {(allowNone || (extraOptions && extraOptions.length > 0)) && (
          <CommandGroup>
            {allowNone && (
              <CommandItem
                value="__none__"
                keywords={[noneLabel]}
                data-checked={noneSelected}
                onSelect={onSelectNone}
              >
                <UserAvatar user={null} size="sm" decorative />
                {noneLabel}
              </CommandItem>
            )}
            {extraOptions?.map((option) => (
              <CommandItem
                key={option.value}
                value={`__extra__:${option.value}`}
                keywords={[option.label]}
                data-checked={extraSelected?.includes(option.value) ?? false}
                onSelect={() => onSelectExtra?.(option.value)}
              >
                {option.icon ?? (
                  <CircleSlash
                    aria-hidden="true"
                    className="size-4 shrink-0 text-muted-foreground"
                  />
                )}
                {option.label}
              </CommandItem>
            ))}
          </CommandGroup>
        )}
        {sections.map((section) => (
          <CommandGroup key={section.key} heading={section.heading}>
            {section.items.map(renderItem)}
          </CommandGroup>
        ))}
      </CommandList>
    </Command>
  );
}

export function UserPicker({
  workspaceId,
  value,
  onChange,
  label,
  noneLabel = t("common.userPicker.unassigned"),
  allowNone = true,
  extraOptions,
  extraValue,
  onSelectExtra,
  filter = () => true,
  disabled,
  id,
  trigger,
  className,
  ...popup
}: UserPickerProps) {
  const { open, setOpen, instant } = usePopup(popup);
  const members = useMembers(workspaceId);
  const users = (members.data ?? []).map((member) => member.user);
  const findUser = useFindUser(workspaceId);
  const activeExtra = extraValue
    ? extraOptions?.find((option) => option.value === extraValue)
    : undefined;
  // Someone who left the workspace can still be chosen here, but is not offered again.
  const selected = activeExtra
    ? undefined
    : (users.find((user) => user.id === value) ?? findUser(value ?? null));
  const missing = members.isPending ? t("common.loading") : t("common.unknownUser");
  const name = activeExtra
    ? activeExtra.label
    : value
      ? selected
        ? personName(selected)
        : missing
      : noneLabel;

  const choose = (userId: string | null) => {
    onChange(userId);
    setOpen(false);
  };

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
              !value && !activeExtra && "text-muted-foreground",
              className,
            )}
          >
            {activeExtra ? (
              (activeExtra.icon ?? (
                <CircleSlash aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
              ))
            ) : (
              <UserAvatar user={selected} size="sm" decorative />
            )}
            {selected ? <PersonName user={selected} /> : <span className="truncate">{name}</span>}
          </Button>
        )}
      </PopoverTrigger>
      <PopoverContent align="start" instant={instant} className="w-72 p-0" aria-label={label}>
        <UserPickerList
          workspaceId={workspaceId}
          selectedValues={value && !activeExtra ? [value] : []}
          noneLabel={noneLabel}
          allowNone={allowNone}
          noneSelected={value === null && !activeExtra}
          onSelectNone={() => choose(null)}
          extraOptions={extraOptions}
          extraSelected={activeExtra ? [activeExtra.value] : []}
          onSelectExtra={(next) => {
            onSelectExtra?.(next);
            setOpen(false);
          }}
          filter={filter}
          onToggleUser={choose}
        />
      </PopoverContent>
    </Popover>
  );
}

interface MultiUserPickerProps extends PopupProps {
  workspaceId: string;
  values: readonly string[];
  onChange: (values: string[]) => void;
  label: string;
  emptyLabel: string;
  /** Value added to values when "none" is toggled, such as "none" for triggers. */
  noneValue?: string;
  noneLabel?: string;
  filter?: (user: MemberUser) => boolean;
  disabled?: boolean;
  id?: string;
  className?: string;
}

/** Multi-select user picker sharing UserPicker's grouping, avatars, search, and disabled filter. */
export function MultiUserPicker({
  workspaceId,
  values,
  onChange,
  label,
  emptyLabel,
  noneValue,
  noneLabel = t("common.userPicker.unassigned"),
  filter,
  disabled,
  id,
  className,
  ...popup
}: MultiUserPickerProps) {
  const { open, setOpen, instant } = usePopup(popup);
  const members = useMembers(workspaceId);
  const users = (members.data ?? []).map((member) => member.user);
  const findUser = useFindUser(workspaceId);
  const userValues = noneValue ? values.filter((item) => item !== noneValue) : values;
  const hasNone = noneValue !== undefined && values.includes(noneValue);

  const displayName = (item: string) => {
    if (noneValue && item === noneValue) return noneLabel;
    const found = users.find((user) => user.id === item) ?? findUser(item);
    if (found) return personName(found);
    return members.isPending ? t("common.loading") : t("common.unknownUser");
  };

  const summary = values.length === 0 ? emptyLabel : values.map(displayName).join(", ");

  const toggle = (item: string) => {
    onChange(
      values.includes(item) ? values.filter((existing) => existing !== item) : [...values, item],
    );
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          disabled={disabled}
          aria-label={`${label}: ${summary}`}
          className={cn(
            "justify-start font-normal",
            values.length === 0 && "text-muted-foreground",
            className,
          )}
        >
          <span className="truncate">{summary}</span>
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" instant={instant} className="w-72 p-0" aria-label={label}>
        <UserPickerList
          workspaceId={workspaceId}
          selectedValues={userValues}
          noneLabel={noneLabel}
          allowNone={noneValue !== undefined}
          noneSelected={hasNone}
          onSelectNone={() => {
            if (noneValue) toggle(noneValue);
          }}
          filter={filter}
          onToggleUser={toggle}
        />
      </PopoverContent>
    </Popover>
  );
}
