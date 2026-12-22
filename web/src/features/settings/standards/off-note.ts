import type { Project } from "@/api/types";
import { t } from "@/i18n";

/** What the list of standards says while they are off. */
export const offNote = ({ dates_from }: Pick<Project, "dates_from">) =>
  t(dates_from === null ? "standards.switch.offNote" : "standards.switch.offNoteDates");
