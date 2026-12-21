import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { queryClient } from "@/api/query-client";
import { loadLocale } from "@/i18n";
import { App } from "./app";
import { router } from "./router";
import { watchSession } from "./session";
import "./index.css";

watchSession(queryClient, router);

const root = document.getElementById("root");
if (!root) throw new Error("The page has no #root element");

await loadLocale();

createRoot(root).render(
  <StrictMode>
    <App router={router} queryClient={queryClient} />
  </StrictMode>,
);
