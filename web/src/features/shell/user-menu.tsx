import { Link } from "@tanstack/react-router";
import { Keyboard, LogOut, Monitor, Moon, Settings, ShieldCheck, Sun } from "lucide-react";
import { useAccount, useChangeLook, useSignOut, useUpdateAccount } from "@/api/account";
import type { ThemeMode } from "@/api/types";
import { ShortcutKeys } from "@/components/shortcut-keys";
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
import { localeNames, locales, setLocale, t, useLocale } from "@/i18n";
import { ariaKeys } from "@/lib/shortcuts";
import { modes, useLook } from "@/lib/theme";
import { navItem } from "./nav-item";
import { openShortcuts } from "./shortcut-list";

export const themeIcons = { system: Monitor, light: Sun, dark: Moon };

export function UserMenu() {
  const account = useAccount();
  const { mode } = useLook();
  const changeLook = useChangeLook();
  const locale = useLocale();
  const update = useUpdateAccount();
  const signOut = useSignOut();

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={`${t("common.user.menu")}: ${account.name}`}
        className={navItem}
      >
        <UserAvatar user={account} size="xs" decorative />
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
        <DropdownMenuItem aria-keyshortcuts={ariaKeys("shortcuts")} onSelect={openShortcuts}>
          <Keyboard aria-hidden="true" />
          {t("shortcuts.title")}
          <ShortcutKeys id="shortcuts" decorative className="ml-auto" />
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuLabel>{t("common.theme.label")}</DropdownMenuLabel>
        <DropdownMenuRadioGroup
          value={mode}
          onValueChange={(next) => changeLook({ mode: next as ThemeMode })}
        >
          {modes.map((name) => {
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
        <DropdownMenuLabel>{t("settings.preferences.language")}</DropdownMenuLabel>
        <DropdownMenuRadioGroup
          value={locale}
          onValueChange={(next) => {
            setLocale(next);
            update.mutate({ locale: next });
          }}
        >
          {locales.map((name) => (
            <DropdownMenuRadioItem key={name} value={name} lang={name}>
              {localeNames[name]}
            </DropdownMenuRadioItem>
          ))}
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
