import { RadioGroup } from "radix-ui";
import { type ReactNode, useId } from "react";
import { useChangeLook } from "@/api/account";
import type { ThemeAccent, ThemeCodeFont, ThemeFont, ThemeGround, ThemeMode } from "@/api/types";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import {
  accents,
  codeFonts,
  defaultLook,
  fonts,
  grounds,
  type Look,
  modes,
  useLook,
} from "@/lib/theme";
import { cn } from "@/lib/utils";
import { accentTileClass, tileClass, tileGrids, tileNameClass, tilePictureClass } from "./measures";

/** Names are the same in every language. "system" has none. */
const fontNames: Record<Exclude<ThemeFont | ThemeCodeFont, "system">, string> = {
  geist: "Geist",
  inter: "Inter",
  "ibm-plex-sans": "IBM Plex Sans",
  "source-sans-3": "Source Sans 3",
  figtree: "Figtree",
  "nunito-sans": "Nunito Sans",
  "atkinson-hyperlegible-next": "Atkinson",
  "source-serif-4": "Source Serif 4",
  "geist-mono": "Geist Mono",
  "jetbrains-mono": "JetBrains Mono",
  "ibm-plex-mono": "IBM Plex Mono",
};

const nameOf = (font: ThemeFont | ThemeCodeFont) =>
  font === "system" ? t("settings.preferences.fontSystem") : fontNames[font];

/** Letters that are easily taken for each other, and signs. */
const codeSample = "if (l1 != O0)";

/** Mode, ground, accent and fonts of the app. Every choice shows itself, and counts at once. */
export function AppearanceSection() {
  const look = useLook();
  const change = useChangeLook();
  const isDefault = (Object.keys(defaultLook) as (keyof Look)[]).every(
    (part) => look[part] === defaultLook[part],
  );
  return (
    <Section
      title={t("settings.preferences.appearance")}
      description={t("settings.preferences.appearanceHint")}
      actions={
        <Button variant="ghost" edge="end" disabled={isDefault} onClick={() => change(defaultLook)}>
          {t("settings.preferences.appearanceReset")}
        </Button>
      }
    >
      <div className="grid gap-4 pt-2">
        <Tiles
          label={t("settings.preferences.mode")}
          value={look.mode}
          onChange={(mode) => change({ mode: mode as ThemeMode })}
          className={tileGrids.mode}
        >
          {modes.map((mode) => (
            <Tile key={mode} value={mode} label={t(`common.theme.${mode}`)}>
              {mode !== "dark" && <Scene look={look} mode="light" />}
              {mode !== "light" && <Scene look={look} mode="dark" />}
            </Tile>
          ))}
        </Tiles>
        <Tiles
          label={t("settings.preferences.ground")}
          value={look.ground}
          onChange={(ground) => change({ ground: ground as ThemeGround })}
          className={tileGrids.ground}
        >
          {grounds.map((ground) => (
            <Tile key={ground} value={ground} label={t(`settings.preferences.ground.${ground}`)}>
              <Scene look={{ ...look, ground }} />
            </Tile>
          ))}
        </Tiles>
        <Tiles
          label={t("settings.preferences.accent")}
          value={look.accent}
          onChange={(accent) => change({ accent: accent as ThemeAccent })}
          className={tileGrids.accent}
        >
          {accents.map((accent) => (
            <Tile
              key={accent}
              value={accent}
              label={t(`settings.preferences.accent.${accent}`)}
              className={accentTileClass}
            >
              <Scene look={{ ...look, accent }} />
            </Tile>
          ))}
        </Tiles>
        <Tiles
          label={t("settings.preferences.font")}
          value={look.font}
          onChange={(font) => change({ font: font as ThemeFont })}
          className={tileGrids.font}
        >
          {fonts.map((font) => (
            <Tile key={font} value={font} label={nameOf(font)}>
              <span
                data-font={font}
                className="grid flex-1 place-items-center bg-background whitespace-nowrap font-sans text-base"
              >
                {t("settings.preferences.fontSample")}
              </span>
            </Tile>
          ))}
        </Tiles>
        <Tiles
          label={t("settings.preferences.codeFont")}
          value={look.codeFont}
          onChange={(codeFont) => change({ codeFont: codeFont as ThemeCodeFont })}
          className={tileGrids.codeFont}
        >
          {codeFonts.map((font) => (
            <Tile key={font} value={font} label={nameOf(font)}>
              <span
                data-code-font={font}
                className="grid flex-1 place-items-center bg-background whitespace-nowrap font-mono text-sm"
              >
                {codeSample}
              </span>
            </Tile>
          ))}
        </Tiles>
      </div>
    </Section>
  );
}

interface TilesProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  className: string;
  children: ReactNode;
}

function Tiles({ label, value, onChange, className, children }: TilesProps) {
  const id = useId();
  return (
    <div className="grid gap-2">
      <span id={id} className="font-medium">
        {label}
      </span>
      <RadioGroup.Root
        aria-labelledby={id}
        value={value}
        onValueChange={onChange}
        className={cn("grid gap-2", className)}
      >
        {children}
      </RadioGroup.Root>
    </div>
  );
}

interface TileProps {
  value: string;
  label: string;
  className?: string;
  children: ReactNode;
}

function Tile({ value, label, className, children }: TileProps) {
  return (
    <RadioGroup.Item
      value={value}
      className={cn(
        tileClass,
        "outline-none hover:bg-muted/60 focus-visible:ring-3 focus-visible:ring-ring/50 data-checked:chosen",
        className,
      )}
    >
      <span aria-hidden="true" className={cn(tilePictureClass, "border")}>
        {children}
      </span>
      <span className={tileNameClass}>{label}</span>
    </RadioGroup.Item>
  );
}

/** The app in small: a panel beside the sidebar's surface, two lines of text and the main button. */
function Scene({ look, mode }: { look: Look; mode?: "light" | "dark" }) {
  return (
    <span
      data-ground={look.ground}
      data-accent={look.accent}
      className={cn("flex min-w-0 flex-1 bg-sidebar p-1", mode)}
    >
      <span className="flex min-w-0 flex-1 flex-col gap-1 rounded-sm border bg-background p-1.5">
        <span className="h-1 w-full rounded-full bg-foreground" />
        <span className="h-1 w-2/3 rounded-full bg-muted-foreground" />
        <span className="mt-auto h-2 w-1/2 rounded-xs border border-button-border bg-button" />
      </span>
    </span>
  );
}
