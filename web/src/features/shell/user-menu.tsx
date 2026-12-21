import { Link } from "@tanstack/react-router";
import { LogOut, Monitor, Moon, Settings, ShieldCheck, Sun } from "lucide-react";
import { useAccount, useSignOut } from "@/api/account";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { setTheme, type Theme, themes, useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { navItem } from "./nav-item";

export const themeIcons = { system: Monitor, light: Sun, dark: Moon };

export function UserMenu() {
  const account = useAccount();
  const theme = useTheme();
  const signOut = useSignOut();

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={`${t("common.user.menu")}: ${account.name}`}
        className={cn(navItem, "h-8")}
      >
        <UserAvatar user={account} size="sm" decorative />
        <span className="truncate">{account.name}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" side="top" className="w-56">
        <DropdownMenuLabel className="truncate">{account.email}</DropdownMenuLabel>
        <DropdownMenuItem asChild>
          <Link to="/settings/profile">
            <Settings aria-hidden="true" />
            {t("common.user.settings")}
          </Link>
        </DropdownMenuItem>
        {account.is_admin && (
          <DropdownMenuItem asChild>
            <Link to="/settings/admin/overview">
              <ShieldCheck aria-hidden="true" />
              {t("common.user.admin")}
            </Link>
          </DropdownMenuItem>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuLabel>{t("common.theme.label")}</DropdownMenuLabel>
        <DropdownMenuRadioGroup value={theme} onValueChange={(next) => setTheme(next as Theme)}>
          {themes.map((name) => {
            const Icon = themeIcons[name];
            return (
              <DropdownMenuRadioItem key={name} value={name}>
                <Icon aria-hidden="true" />
                {t(`common.theme.${name}`)}
              </DropdownMenuRadioItem>
            );
          })}
        </DropdownMenuRadioGroup>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => signOut.mutate()}>
          <LogOut aria-hidden="true" />
          {t("common.user.signOut")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
