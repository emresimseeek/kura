import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { ReportInput, UserReport } from "./types";
import { useAction } from "./use-action";

/** The signed-in person's own reports sent to Kura, newest first. */
export function useKuraReports(enabled = true) {
  return useQuery({
    queryKey: keys.kuraReports,
    queryFn: ({ signal }) => api.get<UserReport[]>("/reports", undefined, signal),
    enabled,
  });
}

export function useCreateKuraReport() {
  return useAction(
    (input: ReportInput) => api.post<UserReport>("/reports", input),
    [keys.kuraReports],
  );
}

export function useAnswerKuraReport() {
  return useAction(
    ({ number, answer }: { number: number; answer: string }) =>
      api.post<UserReport>(`/reports/${number}/answer`, { answer }),
    [keys.kuraReports],
  );
}
