import type { QueryClient } from "@tanstack/react-query";
import { persisted } from "@/lib/persisted";
import { keys } from "./keys";
import { claimStored, forgetStored } from "./stored";
import type { Account } from "./types";

// The tabs of a browser share one session. This mark tells them whose it is, and how it ended.

const markName = "account";
const mark = persisted<string>(markName, "");
const signedOut = "signed-out";
const expired = "expired";

/** The ID of the person who was signed in last, if the session did not end since. */
export function markedAccount(): string | null {
  const value = mark.get();
  return value === "" || value === signedOut || value === expired ? null : value;
}

/** Someone is signed in. What the browser keeps of anybody else goes. */
export function sessionStarted(accountId: string) {
  if (mark.get() === accountId) return;
  mark.set(accountId);
  void claimStored(accountId);
}

/** The person signed out. Wait for it before leaving the page. */
export async function sessionLeft() {
  mark.set(signedOut);
  await forgetStored();
}

/** The server says that there is no session. */
export function sessionExpired() {
  if (markedAccount() === null) return;
  mark.set(expired);
  void forgetStored();
}

interface Handlers {
  onSignedOut: () => void;
  onExpired: () => void;
  /** Somebody else signed in. */
  onOther: () => void;
}

/** Follows what the other tabs say about the session. */
export function followSession(queryClient: QueryClient, handlers: Handlers) {
  const check = (value: string | null) => {
    const account = queryClient.getQueryData<Account>(keys.account);
    if (!account || value === null || value === "" || value === account.id) return;
    if (value === signedOut) handlers.onSignedOut();
    else if (value === expired) handlers.onExpired();
    else handlers.onOther();
  };
  window.addEventListener("storage", (event) => {
    if (event.key === `kura.${markName}`) check(event.newValue);
  });
  // The browser can bring a whole page back, as it was before the person signed out.
  window.addEventListener("pageshow", (event) => {
    if (event.persisted) check(mark.get());
  });
}
