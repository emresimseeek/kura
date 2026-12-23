import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { watchBuild } from "@/api/app-build";
import { queryClient } from "@/api/query-client";
import { markedAccount } from "@/api/session";
import { forgetStored, keepStored } from "@/api/stored";
import { loadLocale } from "@/i18n";
import { watchFocusRing } from "@/lib/focus-ring";
import { watchParts } from "@/lib/lazy-part";
import { initPrint } from "@/lib/print";
import { loadAhead, loadFirstScreen } from "./ahead";
import { App } from "./app";
import { router } from "./router";
import { watchSession } from "./session";
import "./index.css";

watchParts();
watchBuild();
watchFocusRing();
initPrint();
watchSession(queryClient, router);
loadFirstScreen(router);
loadAhead(router, queryClient);

// Signing out does not wait long for the browser to empty its store, so this makes sure of it.
if (markedAccount() === null) void forgetStored();

const root = document.getElementById("root");
if (!root) throw new Error("The page has no #root element");

// Screens without a session show nothing of the person who was here before.
const isGuest =
  /^\/(sign-in|register|forgot-password|reset-password|invite|verify-email|setup|public)\b/;
const owner = isGuest.test(window.location.pathname) ? null : markedAccount();
// The address of this file is another one for every version of the app.
const kept = keepStored({ queryClient, owner, version: import.meta.url });

await Promise.all([loadLocale(), kept]);

createRoot(root).render(
  <StrictMode>
    <App router={router} queryClient={queryClient} />
  </StrictMode>,
);
