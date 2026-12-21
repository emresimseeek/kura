import { useQueryClient } from "@tanstack/react-query";
import { Outlet } from "@tanstack/react-router";
import { useEffect } from "react";
import { connectLive } from "@/api/live";

/** Holds the live connection open for as long as someone is signed in. */
export function LiveUpdates() {
  const queryClient = useQueryClient();
  useEffect(() => connectLive(queryClient), [queryClient]);
  return <Outlet />;
}
