import type { Release } from "@/api/types";
import { nextRelease, releaseWorkflow, sortReleases } from "./release-data";

const release = (name: string, values: Partial<Release> = {}): Release => ({
  id: name,
  project_id: "p",
  name,
  notes: "",
  state: "planned",
  release_date: null,
  released_at: null,
  issue_count: 0,
  done_count: 0,
  ...values,
});

describe("sortReleases", () => {
  it("puts the planned ones first by date, then what is out with the latest on top", () => {
    const sorted = sortReleases([
      release("old", { state: "released", release_date: "2026-01-02", released_at: 1 }),
      release("undated first"),
      release("undated second"),
      release("put away", { state: "archived" }),
      release("later", { release_date: "2026-09-01" }),
      release("new", { state: "released", release_date: "2026-05-02", released_at: 2 }),
      release("sooner", { release_date: "2026-08-01" }),
    ]);
    expect(sorted.map((item) => item.name)).toEqual([
      "sooner",
      "later",
      "undated first",
      "undated second",
      "new",
      "old",
      "put away",
    ]);
  });
});

it("finds the release that finished issues join", () => {
  const out = release("out", { state: "released" });
  expect(
    nextRelease([out, release("undated"), release("dated", { release_date: "2026-08-01" })]),
  ).toMatchObject({ name: "dated" });
  expect(nextRelease([out])).toBeUndefined();
  expect(nextRelease(undefined)).toBeUndefined();
});

it("writes a workflow that sends the tag to the project", () => {
  const text = releaseWorkflow(
    "https://kura.example.com/api/v1/projects/1/releases/publish",
    "APP",
  );
  expect(text).toContain('"https://kura.example.com/api/v1/projects/1/releases/publish" \\\n');
  expect(text).toMatch(/KURA_KEY: \$\{\{ secrets\.KURA_KEY \}\}/);
  expect(text).toContain('-d "{\\"name\\": \\"$GITHUB_REF_NAME\\", \\"include_done\\": true}"');
});
