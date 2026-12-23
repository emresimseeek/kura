import type { RunUsage as Usage, UsageLine } from "@/api/types";
import { tokensOf } from "@/api/usage";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { formatCompact, formatNumber } from "@/lib/format";
import { cn } from "@/lib/utils";

const numbers = [
  { key: "input", name: "issues.tokens.input" },
  { key: "cache_write", name: "issues.tokens.cacheWrite" },
  { key: "output", name: "issues.tokens.output" },
  { key: "cache_read", name: "issues.tokens.cacheRead" },
] as const;

/** The model that used most, and how many others. A helper can have the same one as its agent. */
export function modelsText(lines: UsageLine[]): string {
  const [first, ...others] = new Set(
    [...lines].sort((a, b) => tokensOf(b) - tokensOf(a)).map((line) => line.model),
  );
  if (first === undefined) return "";
  return others.length > 0
    ? t("issues.runs.moreModels", { model: first, more: others.length })
    : first;
}

/** What a run used, as its program counted it. A click shows the parts. */
export function RunUsage({ usage, className }: { usage: Usage; className?: string }) {
  return (
    <Popover>
      <PopoverTrigger
        className={cn(
          "relative flex min-w-0 max-w-[calc(100%-1.75rem)] justify-self-start rounded-sm text-left text-muted-foreground text-xs tabular-nums outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring aria-expanded:text-foreground pointer-coarse:after:absolute pointer-coarse:after:-inset-3",
          className,
        )}
      >
        {/* A long name is cut, the number never. */}
        <span className="truncate">{modelsText(usage.lines)}</span>{" "}
        <span className="shrink-0 whitespace-pre">
          {` · ${t("issues.runs.usage", { tokens: formatCompact(usage.tokens) })}`}
        </span>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-80 gap-3 p-3">
        <p className="flex items-baseline justify-between gap-4">
          <span className="font-medium">{t("issues.tokens.counted")}</span>
          <span className="tabular-nums">{formatNumber(usage.tokens)}</span>
        </p>
        <table className="w-full table-fixed text-right text-xs tabular-nums">
          <thead className="text-muted-foreground">
            <tr>
              {numbers.map(({ key, name }) => (
                <th key={key} scope="col" className="pb-2 pl-2 align-bottom font-normal first:pl-0">
                  {t(name)}
                </th>
              ))}
            </tr>
          </thead>
          {usage.lines.map((line) => (
            <Numbers
              key={`${line.helper} ${line.model}`}
              name={line.helper ? t("issues.runs.helpers", { model: line.model }) : line.model}
              line={line}
            />
          ))}
          {usage.lines.length > 1 && <Numbers name={t("issues.runs.total")} line={usage} />}
        </table>
        {usage.shared > 1 && (
          <p className="text-muted-foreground text-xs">
            {t("issues.runs.shared", { count: usage.shared })}
          </p>
        )}
      </PopoverContent>
    </Popover>
  );
}

function Numbers({ name, line }: { name: string; line: Omit<UsageLine, "model" | "helper"> }) {
  return (
    <tbody className="border-t">
      <tr>
        <th
          scope="rowgroup"
          colSpan={numbers.length}
          title={name}
          className="truncate pt-2 text-left font-medium"
        >
          {name}
        </th>
      </tr>
      <tr>
        {numbers.map(({ key }) => (
          <td key={key} title={formatNumber(line[key])} className="pt-1 pb-2 pl-2 first:pl-0">
            {formatCompact(line[key])}
          </td>
        ))}
      </tr>
    </tbody>
  );
}
