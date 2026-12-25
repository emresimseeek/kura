import { Bot, UserRound } from "lucide-react";
import { fileUrl } from "@/api/client";
import type { Person } from "@/api/types";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { initials } from "@/lib/text";
import { cn } from "@/lib/utils";
import { findAgentProgram, ProgramLogo } from "./agent-programs";

const small = "-right-1 -bottom-1 size-2.5";

/**
 * The robot of an agent stands so far over the corner that it leaves the letters free. In the small
 * pictures these move up and to the left by half of what aside says.
 */
const sizes = {
  xs: { box: "size-4", text: "text-xs", letters: 1, robot: small, aside: "pr-1 pb-1" },
  sm: { box: "size-5", text: "text-xs", letters: 1, robot: small, aside: "pr-1 pb-1" },
  md: {
    box: "size-6",
    text: "text-xs",
    letters: 2,
    robot: "-right-1 -bottom-1 size-3",
    aside: "pb-1",
  },
  lg: {
    box: "size-10",
    text: "text-sm",
    letters: 2,
    robot: "-right-1 -bottom-1 size-4",
    aside: "",
  },
  xl: {
    box: "size-16",
    text: "text-lg",
    letters: 2,
    robot: "-right-0.5 -bottom-0.5 size-5",
    aside: "",
  },
};

interface UserAvatarProps {
  /** Nothing shows the empty outline used for "unassigned". */
  user:
    | (Pick<Person, "name" | "kind" | "avatar_file_id"> & {
        owner_name?: string | null;
        program?: string | null;
      })
    | null
    | undefined;
  size?: keyof typeof sizes;
  /** Set it when the name stands next to the picture, so it is not read twice. */
  decorative?: boolean;
  className?: string;
}

/** An agent is a rounded square with its program logo or a small robot, a person is a circle. */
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
  const display = personName(user);
  const name = agent ? `${display} (${t("common.agent")})` : display;
  const program = agent && !user.avatar_file_id ? findAgentProgram(user.program) : undefined;
  if (program) {
    return (
      <span
        data-slot="user-avatar"
        {...(decorative
          ? { "aria-hidden": true }
          : { role: "img", "aria-label": name, title: name })}
        className={cn("inline-flex items-center justify-center text-foreground", shape, box)}
      >
        <ProgramLogo program={program.id} className="size-[85%]" />
      </span>
    );
  }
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
        <AvatarFallback className={cn("font-medium", style.text, shape, agent && style.aside)}>
          {[...initials(user.name)].slice(0, style.letters).join("")}
        </AvatarFallback>
      </Avatar>
      {agent && (
        <span
          className={cn(
            "absolute flex items-center justify-center rounded-xs bg-foreground text-background ring-1 ring-background",
            style.robot,
          )}
        >
          {/* So small that thin lines would run into a grey spot. */}
          <Bot aria-hidden="true" className="size-[85%]" strokeWidth={2.75} />
        </span>
      )}
    </span>
  );
}
