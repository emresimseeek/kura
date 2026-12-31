import { ChevronDownIcon } from "lucide-react";
import { useEffect, useState } from "react";
import type { AgentSetup, Runner, RunnerModel } from "@/api/types";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { selectTriggerClass } from "@/components/ui/select-class";
import { t } from "@/i18n";
import { commandFilter } from "@/lib/text";
import { cn } from "@/lib/utils";

export const defaultEffortLevels = ["low", "medium", "high", "xhigh"] as const;

const modelSearchThreshold = 8;

const knownEffortLabels = new Set([
  "none",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
  "ultra",
  "persistent",
]);

export type ModelListEmptyReason = "noRunner" | "notInstalled" | "signedOut" | "unavailable";

export function getRunnerModels(
  runner: Runner | undefined,
  program: string,
): readonly RunnerModel[] {
  return runner?.programs[program]?.models ?? [];
}

export function getModelListEmptyReason(
  runner: Runner | undefined,
  program: string,
): ModelListEmptyReason | null {
  if (!runner) return "noRunner";
  const info = runner.programs[program];
  if (!info?.version) return "notInstalled";
  if (!info.signed_in || info.signed_out) return "signedOut";
  if ((info.models?.length ?? 0) === 0) return "unavailable";
  return null;
}

export function getDefaultModel(models: readonly RunnerModel[]): RunnerModel | undefined {
  return models.find((item) => item.default);
}

export function getModelEfforts(
  models: readonly RunnerModel[],
  modelId: string,
): readonly string[] {
  const trimmed = modelId.trim();
  const target = trimmed ? models.find((item) => item.id === trimmed) : getDefaultModel(models);
  if (target?.efforts && target.efforts.length > 0) {
    return target.efforts;
  }
  return defaultEffortLevels;
}

export function effortLabel(effort: string): string {
  if (knownEffortLabels.has(effort)) {
    return t(`agents.settings.effort.${effort}` as "agents.settings.effort.low");
  }
  return effort;
}

export function resolveInitialEnabled(
  hasSetup: boolean,
  setupEnabled: boolean,
  setup: Pick<AgentSetup, "enabled"> | null | undefined,
): boolean {
  if (setup !== undefined) {
    return setup === null ? true : setup.enabled;
  }
  return hasSetup ? setupEnabled : true;
}

export function shouldPreselectRunner(
  setupLoaded: boolean,
  setup: AgentSetup | null | undefined,
  runners: readonly Runner[],
): string | null {
  if (setupLoaded && setup === null && runners.length === 1) {
    return runners[0]?.id ?? null;
  }
  return null;
}

interface ModelPickerProps {
  id?: string;
  label?: string;
  emptyLabel?: string;
  value: string;
  onChange: (value: string) => void;
  models: readonly RunnerModel[];
  disabled?: boolean;
  className?: string;
  resetKey?: string;
}

/** Model selector matching Choice height and edges, with search on long lists and manual entry. */
export function ModelPicker({
  id,
  label,
  emptyLabel,
  value,
  onChange,
  models,
  disabled,
  className,
  resetKey,
}: ModelPickerProps) {
  const ariaLabel = label ?? t("agents.settings.model");
  const [open, setOpen] = useState(false);
  const [manual, setManual] = useState(false);

  // biome-ignore lint/correctness/useExhaustiveDependencies: reset manual mode when context changes
  useEffect(() => {
    setManual(false);
    setOpen(false);
  }, [resetKey]);

  const defaultModel = getDefaultModel(models);
  const defaultLabel =
    emptyLabel ??
    (defaultModel
      ? t("agents.settings.modelDefaultWithName", {
          name: defaultModel.label || defaultModel.id,
        })
      : t("agents.settings.modelDefault"));

  if (models.length === 0 || manual) {
    return (
      <div className="min-w-0">
        <Input
          id={id}
          value={value}
          disabled={disabled}
          placeholder={defaultLabel}
          aria-label={ariaLabel}
          onChange={(event) => onChange(event.target.value)}
          className={className}
        />
        {models.length > 0 && !disabled && (
          <button
            type="button"
            className="mt-1.5 text-muted-foreground text-xs underline underline-offset-4 hover:text-foreground"
            onClick={() => setManual(false)}
          >
            {t("agents.settings.modelChooseFromList")}
          </button>
        )}
      </div>
    );
  }

  const matched = value ? models.find((item) => item.id === value) : undefined;
  const isSavedCustom = value !== "" && !matched;
  const displayLabel = value === "" ? defaultLabel : matched?.label || matched?.id || value;
  const manualLabel = t("agents.settings.modelManual");

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          id={id}
          type="button"
          role="combobox"
          aria-expanded={open}
          aria-label={ariaLabel}
          disabled={disabled}
          className={cn(selectTriggerClass, "w-full font-normal", className)}
        >
          <span className="truncate">{displayLabel}</span>
          <ChevronDownIcon className="pointer-events-none size-4 shrink-0 text-muted-foreground" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className="w-(--radix-popover-trigger-width) min-w-56 p-0"
        aria-label={ariaLabel}
      >
        <Command filter={commandFilter}>
          {models.length > modelSearchThreshold && (
            <CommandInput
              placeholder={t("agents.settings.modelSearch")}
              aria-label={t("agents.settings.modelSearch")}
            />
          )}
          <CommandList>
            <CommandEmpty>{t("agents.settings.modelEmpty")}</CommandEmpty>
            <CommandGroup>
              <CommandItem
                value="__default__"
                keywords={[defaultLabel]}
                data-checked={value === ""}
                onSelect={() => {
                  onChange("");
                  setOpen(false);
                }}
              >
                <span className="truncate">{defaultLabel}</span>
              </CommandItem>
              {isSavedCustom && (
                <CommandItem
                  value={value}
                  keywords={[value]}
                  data-checked
                  onSelect={() => {
                    onChange(value);
                    setOpen(false);
                  }}
                >
                  <span className="truncate">{value}</span>
                </CommandItem>
              )}
              {models.map((item) => (
                <CommandItem
                  key={item.id}
                  value={item.id}
                  keywords={[item.id, item.label ?? ""]}
                  data-checked={value === item.id}
                  onSelect={() => {
                    onChange(item.id);
                    setOpen(false);
                  }}
                >
                  <span className="truncate">{item.label || item.id}</span>
                </CommandItem>
              ))}
              <CommandItem
                value="__manual__"
                keywords={[manualLabel]}
                onSelect={() => {
                  setOpen(false);
                  setManual(true);
                }}
              >
                <span className="truncate">{manualLabel}</span>
              </CommandItem>
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
