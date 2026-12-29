import { useQuery } from "@tanstack/react-query";
import { api } from "./client";
import { keys } from "./keys";
import type { Question, ReportInput, UserReport } from "./types";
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
    ({ number, answer, question_id }: { number: number; answer: string; question_id?: string }) =>
      api.post<UserReport>(
        `/reports/${number}/answer`,
        question_id ? { answer, question_id } : { answer },
      ),
    [keys.kuraReports],
  );
}

export function useAskReportSender() {
  return useAction(
    ({ issueId, body }: { issueId: string; body: string }) =>
      api.post<Question>(`/issues/${issueId}/report/question`, { body }),
    [["issue"]],
  );
}

export function useWithdrawReportQuestion() {
  return useAction(
    (questionId: string) => api.post<Question>(`/questions/${questionId}/withdraw`),
    [["issue"]],
  );
}
