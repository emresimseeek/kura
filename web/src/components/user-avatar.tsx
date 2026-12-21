import { Bot, CircleUserRound } from "lucide-react";
import { fileUrl } from "@/api/client";
import type { User } from "@/api/types";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { t } from "@/i18n";
import { initials } from "@/lib/text";
import { cn } from "@/lib/utils";

const sizes = {
  xs: "size-4 text-[8px]",
  sm: "size-5 text-[9px]",
  md: "size-6 text-[10px]",
  lg: "size-10 text-sm",
  xl: "size-16 text-xl",
};

interface UserAvatarProps {
  /** Nothing shows the empty outline used for "unassigned". */
  user: Pick<User, "name" | "kind" | "avatar_file_id"> | null | undefined;
  size?: keyof typeof sizes;
  /** Set it when the name stands next to the picture, so it is not read twice. */
  decorative?: boolean;
  className?: string;
}

/** An agent is a rounded square with a small robot, a person is a circle. */
export function UserAvatar({ user, size = "md", decorative = false, className }: UserAvatarProps) {
  const box = cn(sizes[size].split(" ")[0], "shrink-0", className);
  if (!user) {
    return (
      <CircleUserRound
        role={decorative ? undefined : "img"}
        aria-hidden={decorative}
        aria-label={decorative ? undefined : t("common.userPicker.unassigned")}
        className={cn(box, "text-muted-foreground")}
        strokeWidth={1.5}
      />
    );
  }

  const agent = user.kind === "agent";
  const shape = agent ? "rounded-[28%]" : "rounded-full";
  const name = agent ? `${user.name} (${t("common.agent")})` : user.name;
  return (
    <span
      {...(decorative ? { "aria-hidden": true } : { role: "img", "aria-label": name, title: name })}
      className={cn("relative inline-flex", box)}
    >
      <Avatar className={cn("size-full after:rounded-[inherit]", shape)}>
        {user.avatar_file_id && (
          <AvatarImage src={fileUrl(user.avatar_file_id)} alt="" className={shape} />
        )}
        <AvatarFallback className={cn("font-medium", sizes[size].split(" ")[1], shape)}>
          {initials(user.name)}
        </AvatarFallback>
      </Avatar>
      {agent && (
        <span className="absolute -right-0.5 -bottom-0.5 flex size-[55%] max-h-5 max-w-5 items-center justify-center rounded-[3px] bg-foreground text-background ring-1 ring-background">
          <Bot aria-hidden="true" className="size-[80%]" />
        </span>
      )}
    </span>
  );
}
