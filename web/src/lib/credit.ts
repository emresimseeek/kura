import type { Person } from "@/api/types";
import { t } from "@/i18n";
import { personName } from "./person";

/**
 * Names who did something: a person, or what an imported file said, which nobody has checked. With
 * neither, the account was deleted.
 */
export function creditName(person: Person | undefined, imported: string | null): string {
  if (person) return personName(person);
  return imported ? t("common.importedUser", { name: imported }) : t("common.unknownUser");
}
