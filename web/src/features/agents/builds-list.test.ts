import type { AgentBuild } from "@/api/types";
import { sortBuilds } from "./builds-list";

const makeBuild = (over: Partial<AgentBuild>): AgentBuild => ({
  id: "b1",
  job_id: "j1",
  issue_id: null,
  issue_key: "LNT-1",
  project_id: "p1",
  runner_id: "r1",
  command: "go test ./...",
  state: "done",
  sort_order: 0,
  queued_at: 100,
  started_at: 110,
  ended_at: 120,
  exit_code: 0,
  ...over,
});

describe("sortBuilds", () => {
  it("orders running first, then waiting by sort_order/age, then newest finished", () => {
    const list = [
      makeBuild({ id: "done-old", state: "done", ended_at: 200 }),
      makeBuild({
        id: "wait-2",
        state: "waiting",
        sort_order: 2,
        queued_at: 10,
        started_at: null,
        ended_at: null,
      }),
      makeBuild({ id: "run-1", state: "running", started_at: 50, ended_at: null }),
      makeBuild({ id: "done-new", state: "failed", ended_at: 500, exit_code: 1 }),
      makeBuild({
        id: "wait-1",
        state: "waiting",
        sort_order: 1,
        queued_at: 90,
        started_at: null,
        ended_at: null,
      }),
    ];
    expect(sortBuilds(list).map((b) => b.id)).toEqual([
      "run-1",
      "wait-1",
      "wait-2",
      "done-new",
      "done-old",
    ]);
  });
});
