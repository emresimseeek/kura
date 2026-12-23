import { ChartSpline, Table2 } from "lucide-react";
import { type KeyboardEvent, type ReactNode, useEffect, useRef, useState } from "react";
import { Section } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { t } from "@/i18n";
import { formatNumber } from "@/lib/format";
import { chartHeight, legendClass } from "./skeletons";

export interface Series {
  name: string;
  /** null has no value yet. */
  values: (number | null)[];
  /** "solid" is what happened, "quiet" is what it is compared with. */
  tone: "solid" | "quiet";
}

interface ChartProps {
  kind: "line" | "bar";
  title: string;
  /** 3 below a heading of its own. */
  level?: 2 | 3;
  /** Names of the columns along the x axis. */
  labels: string[];
  labelHeading: string;
  series: Series[];
  /** Stands beside the title, such as the choice of what is shown. */
  controls?: ReactNode;
  /** Says what the numbers start from. */
  note?: string;
  /** The last column is not over yet, so it is drawn quieter. */
  running?: boolean;
  /** Writes a number in full, for the tooltip and the table. */
  format?: (value: number) => string;
  /** Writes a number at the axis, where the usual form is too long. */
  axis?: (value: number) => string;
  /** Says why there is no value. Without it a dash stands there, and nothing in the chart. */
  missing?: string;
  /** What there is no room for in the chart: more columns of the table. */
  more?: Column[];
}

interface Column {
  name: string;
  cells: string[];
}

/** Fits a date with its year. */
const longestLabel = 12;
const margin = { top: 8, bottom: 24 };
/** Room for the numbers of the y axis: four digits, more only when they are needed. */
const axisWidth = (largest: string) => Math.max(32, largest.length * 8 + 8);

function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(600);
  useEffect(() => {
    const element = ref.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry?.contentRect.width) setWidth(entry.contentRect.width);
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

/** A round step so that about four grid lines cover the largest value. */
function ticks(largest: number): number[] {
  const rough = Math.max(largest, 1) / 4;
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = Math.max(1, ([1, 2, 5, 10].find((n) => n * power >= rough) ?? 10) * power);
  const count = Math.ceil(Math.max(largest, 1) / step);
  return Array.from({ length: count + 1 }, (_, index) => index * step);
}

const rounded = (value: number) => formatNumber(Math.round(value * 10) / 10);

/**
 * A titled line or bar chart with a tooltip, and the same numbers as a table. Its numbers stand on
 * the left edge and its lines end on the right one, so charts side by side share their lines.
 */
export function Chart({
  kind,
  title,
  level,
  labels,
  labelHeading,
  series,
  controls,
  note,
  running = false,
  format,
  axis = formatNumber,
  missing,
  more = [],
}: ChartProps) {
  const shown = (value: number | null) =>
    value === null ? (missing ?? "–") : (format ?? rounded)(value);
  const [ref, width] = useWidth();
  const [active, setActive] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  const marks = ticks(Math.max(0, ...series.flatMap((item) => item.values.map((v) => v ?? 0))));
  const top = marks.at(-1) ?? 1;
  const start = axisWidth(axis(top));
  const plotWidth = width - start;
  const plotHeight = chartHeight - margin.top - margin.bottom;
  const band = plotWidth / Math.max(labels.length, 1);
  const x = (index: number) => start + band * (index + 0.5);
  const y = (value: number) => margin.top + plotHeight * (1 - value / top);
  const longest = Math.min(longestLabel, Math.max(0, ...labels.map((label) => label.length)));
  const every = Math.max(
    1,
    Math.ceil((labels.length * (longest * 7 + 8)) / Math.max(plotWidth, 1)),
  );
  // The present stays named, also where there is no room for every label.
  const firstLabel = running ? (labels.length - 1) % every : 0;
  const isRunning = (index: number) => running && index === labels.length - 1;
  /** Quieter where it is not over yet, without the lines behind it showing through. */
  const shade = (color: string, index: number) =>
    isRunning(index) ? `color-mix(in oklab, ${color} 50%, var(--background))` : color;
  const barWidth = Math.max(2, Math.min(24, (band * 0.7) / series.length - 2));

  const onKeyDown = (event: KeyboardEvent) => {
    const step = event.key === "ArrowRight" ? 1 : event.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    event.preventDefault();
    const next = active === null ? 0 : active + step;
    setActive(Math.min(labels.length - 1, Math.max(0, next)));
  };

  const linePath = (values: (number | null)[]) =>
    values
      .map((value, index) =>
        value === null
          ? ""
          : `${index === 0 || values[index - 1] === null ? "M" : "L"}${x(index)} ${y(value)}`,
      )
      .join("");

  return (
    <Section
      title={title}
      level={level}
      actions={
        <div className="flex items-center gap-2">
          {controls}
          <Button variant="outline" onClick={() => setTable(!table)}>
            {table ? <ChartSpline aria-hidden="true" /> : <Table2 aria-hidden="true" />}
            <span className="@max-xl:sr-only">
              {t(table ? "planning.report.showChart" : "planning.report.showTable")}
            </span>
          </Button>
        </div>
      }
    >
      <div className={legendClass}>
        <ul className="flex flex-wrap gap-4">
          {series.map((item) => (
            <li key={item.name} className="flex items-center gap-1.5">
              <Swatch kind={kind} tone={item.tone} />
              {item.name}
            </li>
          ))}
        </ul>
        {/* With a format of its own the note is the unit of the axis, which a table does not have. */}
        {note && !(table && format) && <p className="text-muted-foreground tabular-nums">{note}</p>}
      </div>
      {table && (
        <DataTable
          labels={labels}
          labelHeading={labelHeading}
          columns={[
            ...series.map(({ name, values }) => ({
              name,
              cells: labels.map((_, index) => shown(values[index] ?? null)),
            })),
            ...more,
          ]}
        />
      )}
      <div ref={ref} className="relative" hidden={table}>
        <svg
          width={width}
          height={chartHeight}
          role="application"
          aria-label={t("planning.report.chartLabel", { title })}
          // biome-ignore lint/a11y/noNoninteractiveTabindex: arrow keys read the values
          tabIndex={0}
          onKeyDown={onKeyDown}
          onBlur={() => setActive(null)}
          onPointerLeave={() => setActive(null)}
          onPointerMove={(event) => {
            const left = event.clientX - event.currentTarget.getBoundingClientRect().left;
            const index = Math.floor((left - start) / band);
            setActive(index >= 0 && index < labels.length ? index : null);
          }}
          className="block rounded-md text-xs tabular-nums outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {marks.map((mark) => (
            <g key={mark}>
              <line x1={start} x2={width} y1={y(mark)} y2={y(mark)} stroke="var(--border)" />
              <text y={y(mark) + 4} fill="var(--muted-foreground)">
                {axis(mark)}
              </text>
            </g>
          ))}
          {labels.map((label, index) =>
            index % every === firstLabel ? (
              <text
                // biome-ignore lint/suspicious/noArrayIndexKey: names may repeat
                key={index}
                // Words are wider than a date, so the last one ends with the lines.
                x={isRunning(index) ? width : x(index)}
                y={chartHeight - 6}
                textAnchor={isRunning(index) ? "end" : "middle"}
                fill="var(--muted-foreground)"
              >
                {label.length > longestLabel ? `${label.slice(0, longestLabel - 1)}…` : label}
              </text>
            ) : null,
          )}
          {active !== null && (
            <rect
              x={x(active) - band / 2}
              y={margin.top}
              width={band}
              height={plotHeight}
              fill="var(--foreground)"
              opacity={0.06}
            />
          )}
          {series.map((item, at) =>
            kind === "line" ? (
              <g key={item.name}>
                <path
                  d={linePath(item.values)}
                  fill="none"
                  strokeWidth={2}
                  stroke={item.tone === "solid" ? "var(--primary)" : "var(--muted-foreground)"}
                  strokeDasharray={item.tone === "quiet" ? "4 4" : undefined}
                />
                {item.tone === "solid" &&
                  item.values.map((value, index) =>
                    value === null ? null : (
                      <circle
                        // biome-ignore lint/suspicious/noArrayIndexKey: a point is its position
                        key={index}
                        cx={x(index)}
                        cy={y(value)}
                        r={index === active ? 5 : 3}
                        fill={isRunning(index) ? "var(--background)" : "var(--primary)"}
                        stroke={isRunning(index) ? "var(--primary)" : "var(--background)"}
                        strokeWidth={isRunning(index) ? 1.5 : 1}
                      />
                    ),
                  )}
              </g>
            ) : (
              item.values.map((value, index) =>
                value === null && missing !== undefined ? (
                  // No bar would look like nothing.
                  <text
                    // biome-ignore lint/suspicious/noArrayIndexKey: a bar is its position
                    key={`${item.name}-${index}`}
                    x={x(index)}
                    y={y(0) - 8}
                    textAnchor="middle"
                    fill="var(--muted-foreground)"
                  >
                    ?
                  </text>
                ) : (
                  <rect
                    // biome-ignore lint/suspicious/noArrayIndexKey: a bar is its position
                    key={`${item.name}-${index}`}
                    x={x(index) + (at - series.length / 2) * (barWidth + 2) + 1}
                    y={y(value ?? 0)}
                    width={barWidth}
                    height={y(0) - y(value ?? 0)}
                    rx={2}
                    fill={shade(item.tone === "solid" ? "var(--primary)" : "var(--muted)", index)}
                    stroke={
                      item.tone === "solid" ? "none" : shade("var(--muted-foreground)", index)
                    }
                  />
                ),
              )
            ),
          )}
        </svg>
        <div aria-live="polite">
          {active !== null && (
            <Tooltip at={x(active)} width={width}>
              <p className="font-medium">{labels[active]}</p>
              {series.map((item) => (
                <p key={item.name} className="flex justify-between gap-3 tabular-nums">
                  <span className="text-muted-foreground">{item.name}</span>
                  {shown(item.values[active] ?? null)}
                </p>
              ))}
            </Tooltip>
          )}
        </div>
      </div>
    </Section>
  );
}

/**
 * Beside a place in a chart of this width, on the side with more room and never past the edge. It is
 * as wide as its text wherever it stands: 100% is its own width here, which only a transform knows.
 */
function Tooltip({ at, width, children }: { at: number; width: number; children: ReactNode }) {
  const left =
    at > width / 2 ? `max(0px, ${at - 8}px - 100%)` : `min(${at + 8}px, ${width}px - 100%)`;
  return (
    <div
      className="pointer-events-none absolute top-2 left-0 w-max min-w-32 max-w-64 rounded-lg border bg-popover px-2 py-1 text-popover-foreground text-xs shadow-md"
      style={{ transform: `translateX(${left})` }}
    >
      {children}
    </div>
  );
}

function Swatch({ kind, tone }: { kind: "line" | "bar"; tone: Series["tone"] }) {
  const color = tone === "solid" ? "var(--primary)" : "var(--muted-foreground)";
  return (
    <svg width={kind === "line" ? 16 : 10} height="10" aria-hidden="true">
      {kind === "line" ? (
        <line
          x1="0"
          x2="16"
          y1="5"
          y2="5"
          stroke={color}
          strokeWidth="2"
          strokeDasharray={tone === "quiet" ? "4 4" : undefined}
        />
      ) : (
        <rect
          x="0.5"
          y="0.5"
          width="9"
          height="9"
          rx="2"
          fill={tone === "solid" ? color : "var(--muted)"}
          stroke={color}
        />
      )}
    </svg>
  );
}

function DataTable({
  labels,
  labelHeading,
  columns,
}: Pick<ChartProps, "labels" | "labelHeading"> & { columns: Column[] }) {
  return (
    <Table boxClassName="max-h-80">
      <TableHeader>
        <TableRow>
          <TableHead>{labelHeading}</TableHead>
          {columns.map(({ name }) => (
            <TableHead key={name} className="text-right">
              {name}
            </TableHead>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {labels.map((label, index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: names may repeat
          <TableRow key={index}>
            <TableCell>{label}</TableCell>
            {columns.map(({ name, cells }) => (
              <TableCell key={name} className="text-right tabular-nums">
                {cells[index]}
              </TableCell>
            ))}
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
