import { useEffect } from "react";
import { useAccount } from "@/api/account";
import type { Page } from "@/api/types";
import { persisted } from "@/lib/persisted";

/** The page read last, by person and wiki. A browser can have more than one person. */
const lastPages = persisted<Record<string, string>>("wiki.last", {});

const keyOf = (accountId: string, spaceId: string) => `${accountId}.${spaceId}`;

/** The ID of the page this person read last in a wiki. It may be gone by now. */
export function useLastPage(spaceId: string): string | undefined {
  const account = useAccount();
  return lastPages.use()[keyOf(account.id, spaceId)];
}

export function useRememberPage(page: Page) {
  const key = keyOf(useAccount().id, page.space_id);
  const { id } = page;
  const trashed = page.deleted_at !== null;
  useEffect(() => {
    if (trashed || lastPages.get()[key] === id) return;
    lastPages.set({ ...lastPages.get(), [key]: id });
  }, [key, id, trashed]);
}
