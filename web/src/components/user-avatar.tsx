import { Bot, UserRound } from "lucide-react";
import { fileUrl } from "@/api/client";
import type { Person } from "@/api/types";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { t } from "@/i18n";
import { initials } from "@/lib/text";
import { cn } from "@/lib/utils";

const sizes = {
  xs: { box: "size-4", text: "text-xs", letters: 1 },
  sm: { box: "size-5", text: "text-xs", letters: 1 },
  md: { box: "size-6", text: "text-xs", letters: 2 },
  lg: { box: "size-10", text: "text-sm", letters: 2 },
  xl: { box: "size-16", text: "text-lg", letters: 2 },
};

interface UserAvatarProps {
  /** Nothing shows the empty outline used for "unassigned". */
  user: Pick<Person, "name" | "kind" | "avatar_file_id"> | null | undefined;
  size?: keyof typeof sizes;
  /** Set it when the name stands next to the picture, so it is not read twice. */
  decorative?: boolean;
  className?: string;
}

/** An agent is a rounded square with a small robot, a person is a circle. */
export function UserAvatar({ user, size = "md", decorative = false, className }: UserAvatarProps) {
  const style = sizes[size];
  const box = cn(style.box, "shrink-0", className);
  if (!user) {
    return (
      <span
        data-slot="user-avatar"
        {...(decorative
          ? { "aria-hidden": true }
          : { role: "img", "aria-label": t("common.userPicker.unassigned") })}
        className={cn(
          "inline-flex items-center justify-center rounded-full border text-muted-foreground",
          box,
        )}
      >
        <UserRound aria-hidden="true" className="size-[65%]" />
      </span>
    );
  }

  const agent = user.kind === "agent";
  const shape = agent ? "rounded-sm" : "rounded-full";
  const name = agent ? `${user.name} (${t("common.agent")})` : user.name;
  return (
    <span
      data-slot="user-avatar"
      {...(decorative ? { "aria-hidden": true } : { role: "img", "aria-label": name, title: name })}
      className={cn("relative inline-flex", box)}
    >
      <Avatar className={cn("size-full after:rounded-[inherit]", shape)}>
        {user.avatar_file_id && (
          <AvatarImage src={fileUrl(user.avatar_file_id)} alt="" className={shape} />
        )}
        <AvatarFallback className={cn("font-medium", style.text, shape)}>
          {[...initials(user.name)].slice(0, style.letters).join("")}
        </AvatarFallback>
      </Avatar>
      {agent && (
        <span className="absolute -right-0.5 -bottom-0.5 flex size-[55%] max-h-5 max-w-5 items-center justify-center rounded-sm bg-foreground text-background ring-1 ring-background">
          <Bot aria-hidden="true" className="size-[80%]" />
        </span>
      )}
    </span>
  );
}
