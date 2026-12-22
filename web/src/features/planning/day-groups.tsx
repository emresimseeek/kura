import { addDays } from "date-fns";
import type { ReactNode } from "react";
import { GroupHeader } from "@/components/layout";
import { t } from "@/i18n";
import { formatDay, toDay } from "@/lib/format";
import { groupBy } from "./group";

function dayName(day: string): string {
  if (day === toDay(new Date())) return t("planning.today");
  if (day === toDay(addDays(new Date(), -1))) return t("planning.yesterday");
  return formatDay(day);
}

/** Rows below a heading for each day. */
export function DayGroups<Item>({
  items,
  time,
  children,
}: {
  items: Item[];
  /** When it happened, as a timestamp. */
  time: (item: Item) => number;
  /** One li. */
  children: (item: Item) => ReactNode;
}) {
  return [...groupBy(items, (item) => toDay(new Date(time(item))))].map(([day, group]) => (
    <section key={day}>
      <GroupHeader title={dayName(day)} />
      <ul className="divide-y border-b">{group.map(children)}</ul>
    </section>
  ));
}
