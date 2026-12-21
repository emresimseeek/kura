import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { setUnauthenticatedHandler } from "@/api/client";
import { keys } from "@/api/keys";
import { queryClient } from "@/api/query-client";
import { App } from "./app";
import { router } from "./router";
import "./index.css";

setUnauthenticatedHandler(() => {
  // Without an account in the cache there was no session to lose, and the route guards decide.
  if (!queryClient.getQueryData(keys.account)) return;
  queryClient.clear();
  void router.navigate({ to: "/sign-in", search: { redirect: router.state.location.href } });
});

const root = document.getElementById("root");
if (!root) throw new Error("The page has no #root element");

createRoot(root).render(
  <StrictMode>
    <App router={router} queryClient={queryClient} />
  </StrictMode>,
);
