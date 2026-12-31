import { QueryClient } from "@tanstack/react-query";
import { type ApiCall, mockApi } from "@/test/mock-api";
import { keys } from "./keys";
import { fetchNewJobSteps, jobStepsQuery } from "./runners";
import type { JobStep } from "./types";

function makeStep(seq: number, attempt: number): JobStep {
  return {
    job_id: "j1",
    seq,
    attempt,
    kind: "text",
    title: `Step ${seq}`,
    body: `Body ${seq}`,
    at: 1_000 + seq,
    ms: 10,
  };
}

function makeTwoAttemptSteps(attemptOneCount: number, attemptTwoCount: number): JobStep[] {
  const steps: JobStep[] = [];
  for (let seq = 1; seq <= attemptOneCount; seq++) {
    steps.push(makeStep(seq, 1));
  }
  for (let i = 1; i <= attemptTwoCount; i++) {
    steps.push(makeStep(attemptOneCount + i, 2));
  }
  return steps;
}

function serveStepPages(steps: readonly JobStep[]) {
  return mockApi({
    "GET /jobs/j1/steps": (call: ApiCall) => {
      const after = Number(call.query.after ?? "-1");
      return steps.filter((step) => step.seq > after).slice(0, 200);
    },
  });
}

describe("job steps pagination", () => {
  it("loads every page on first load across two attempts", async () => {
    const allSteps = makeTwoAttemptSteps(224, 15);
    const calls = serveStepPages(allSteps);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const loaded = await client.fetchQuery(jobStepsQuery("j1"));

    expect(calls.map((call) => call.query.after)).toEqual(["-1", "200"]);
    expect(calls.every((call) => call.signal !== undefined)).toBe(true);
    expect(loaded).toHaveLength(239);
    expect(loaded[0]).toMatchObject({ seq: 1, attempt: 1 });
    expect(loaded[223]).toMatchObject({ seq: 224, attempt: 1 });
    expect(loaded[224]).toMatchObject({ seq: 225, attempt: 2 });
    expect(loaded[238]).toMatchObject({ seq: 239, attempt: 2 });
  });

  it("loads every missing page on live fetch when more than 200 steps behind", async () => {
    const allSteps = makeTwoAttemptSteps(224, 15);
    const calls = serveStepPages(allSteps);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData<JobStep[]>(keys.jobSteps("j1"), allSteps.slice(0, 10));
    await client.invalidateQueries({
      queryKey: keys.jobSteps("j1"),
      exact: true,
      refetchType: "none",
    });
    const updatedAt = client.getQueryState(keys.jobSteps("j1"))?.dataUpdatedAt;

    await fetchNewJobSteps(client, "j1", 239);

    expect(calls.map((call) => call.query.after)).toEqual(["10", "210"]);
    const cached = client.getQueryData<JobStep[]>(keys.jobSteps("j1")) ?? [];
    expect(cached).toHaveLength(239);
    expect(client.getQueryState(keys.jobSteps("j1"))?.isInvalidated).toBe(true);
    expect(client.getQueryState(keys.jobSteps("j1"))?.dataUpdatedAt).toBe(updatedAt);
    expect(cached[0]).toMatchObject({ seq: 1, attempt: 1 });
    expect(cached[223]).toMatchObject({ seq: 224, attempt: 1 });
    expect(cached[224]).toMatchObject({ seq: 225, attempt: 2 });
    expect(cached[238]).toMatchObject({ seq: 239, attempt: 2 });
  });

  it("stops after an empty page when the total is an exact multiple of 200", async () => {
    const allSteps = makeTwoAttemptSteps(200, 0);
    const calls = serveStepPages(allSteps);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    const loaded = await client.fetchQuery(jobStepsQuery("j1"));

    expect(calls.map((call) => call.query.after)).toEqual(["-1", "200"]);
    expect(loaded).toHaveLength(200);
    expect(loaded[199]).toMatchObject({ seq: 200, attempt: 1 });
  });
});
