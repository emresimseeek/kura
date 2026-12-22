import type { Release } from "@/api/types";
import {
  firstWords,
  nextName,
  nextRelease,
  releasesByYear,
  releaseWorkflow,
  sortReleases,
} from "./release-data";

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
  notes_from: "own",
  change_count: 0,
  git: null,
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

it("parts what is out by its year, and takes the day it went out where no date is given", () => {
  const out = (name: string, release_date: string | null, released_at = 1) =>
    release(name, { state: "released", release_date, released_at });
  const years = releasesByYear([
    out("c", "2027-01-02"),
    out("b", "2026-12-30"),
    out("a", null, Date.UTC(2026, 5, 1)),
  ]);
  expect(years.map(({ year, releases }) => [year, releases.map(({ name }) => name)])).toEqual([
    [2027, ["c"]],
    [2026, ["b", "a"]],
  ]);
  expect(releasesByYear([])).toEqual([]);
});

it("finds the release that finished issues join", () => {
  const out = release("out", { state: "released" });
  expect(
    nextRelease([out, release("undated"), release("dated", { release_date: "2026-08-01" })]),
  ).toMatchObject({ name: "dated" });
  expect(nextRelease([out])).toBeUndefined();
  expect(nextRelease(undefined)).toBeUndefined();
});

it.each([
  [[], "v1.0.0"],
  [["v1.4.0"], "v1.5.0"],
  [["1.4.0", "1.3.0"], "1.5.0"],
  [["v1.4.1", "v1.4.0"], "v1.4.2"],
  [["v1.9.0", "v1.10.0"], "v1.11.0"],
  [["v2.0.0", "v1.4.2", "v1.4.1"], "v2.1.0"],
  [["3.1"], "3.2"],
  [["2026.12", "2026.11"], "2027.1"],
  [["2027.1", "2026.12"], "2027.2"],
  [["v1.4.0 Import from other tools", "v1.3.0"], "v1.5.0"],
  [["Winter campaign", "v1.2.0"], "v1.3.0"],
  [["Winter campaign"], ""],
])("names the version after %j", (names, name) => {
  expect(nextName(names, 2027)).toBe(name);
});

it("takes the first words of notes without headings, marks and keys", () => {
  const notes = `## Added

- APP-12 Sign in with a **passkey**
- See [the page](https://example.com) about
  \`keys\`.
- Faster start`;
  expect(firstWords(notes)).toBe("Sign in with a passkey. See the page about keys. Faster start");
  expect(firstWords("# Only a heading")).toBe("");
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
