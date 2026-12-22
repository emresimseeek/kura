import type { CodeChange, CodeIssue, Release } from "@/api/types";
import { codeParts, gitPlace, ownTitle } from "./release-code";

const issue = (key: string, values: Partial<CodeIssue> = {}): CodeIssue => ({
  id: key,
  project_id: "p",
  key,
  title: key,
  status_id: "s",
  resolved_at: null,
  release_ids: [],
  found_in: "title",
  moves: true,
  refused: null,
  later: null,
  ...values,
});

const change = (number: number, values: Partial<CodeChange> = {}): CodeChange => ({
  id: String(number),
  repo_id: "r",
  repo: "nova-works/rocket",
  number,
  sha: null,
  title: `Change ${number}`,
  url: `https://github.com/nova-works/rocket/pull/${number}`,
  author: "ada",
  bot: false,
  state: "merged",
  build_state: null,
  build_url: null,
  merged_at: 1,
  issues: [],
  hidden_issues: 0,
  ...values,
});

const ids = (changes: CodeChange[] = []) => changes.map((item) => item.id);

describe("codeParts", () => {
  it("shows every merged change somewhere", () => {
    const parts = codeParts(
      {
        changes: [
          change(1, { issues: [issue("A-1", { release_ids: ["next"] })] }),
          change(2, { issues: [issue("A-2")] }),
          change(3),
          change(4, { bot: true }),
          change(5, { hidden_issues: 1 }),
        ],
        related: [],
      },
      "next",
      true,
    );
    expect(ids(parts.byIssue.get("A-1"))).toEqual(["1"]);
    expect(parts.elsewhere.map((item) => [item.issue.key, ids(item.changes)])).toEqual([
      ["A-2", ["2"]],
    ]);
    expect(ids(parts.loose)).toEqual(["3"]);
    expect(ids(parts.updates)).toEqual(["4"]);
    expect(ids(parts.hidden)).toEqual(["5"]);
  });

  it("does not repeat finished issues that the screen lists as in no release", () => {
    const code = {
      changes: [change(1, { issues: [issue("A-1", { resolved_at: 5 })] })],
      related: [],
    };
    expect(codeParts(code, "next", true).elsewhere).toEqual([]);
    expect(codeParts(code, "next", false).elsewhere).toHaveLength(1);
  });

  it("puts what is still open first and leaves out what was closed", () => {
    const issues = [issue("A-1", { release_ids: ["next"] })];
    const parts = codeParts(
      {
        changes: [change(1, { issues })],
        related: [
          change(2, { issues, state: "closed" }),
          change(3, { issues }),
          change(4, { issues, state: "draft" }),
        ],
      },
      "next",
      true,
    );
    expect(ids(parts.byIssue.get("A-1"))).toEqual(["4", "1", "3"]);
  });
});

const release = (values: Partial<Release>, git?: Partial<Release["git"]>): Release => ({
  id: "r",
  project_id: "p",
  name: "v1.4.0",
  notes: "",
  notes_from: "own",
  state: "released",
  release_date: null,
  released_at: 100,
  issue_count: 0,
  done_count: 0,
  change_count: 0,
  ...values,
  git: git
    ? {
        tag: "v1.4.0",
        title: "",
        url: "",
        draft: false,
        prerelease: false,
        published_at: null,
        gone: false,
        other_notes: null,
        build_state: null,
        build_url: null,
        compare_url: null,
        ...git,
      }
    : null,
});

describe("ownTitle", () => {
  it.each([
    ["v1.4.0", ""],
    ["1.4.0", ""],
    ["v1.4.0: Faster search", "Faster search"],
    ["1.4.0 - Faster search", "Faster search"],
    ["Faster search", "Faster search"],
    ["v1.4.01 Faster search", "v1.4.01 Faster search"],
  ])("makes of %j the title %j", (title, own) => {
    expect(ownTitle(release({}, { title }))).toBe(own);
  });
});

describe("gitPlace", () => {
  const repo = { connected_at: 200, past: "off", read_at: 300 };
  it("says where GitHub has it", () => {
    expect(gitPlace(release({}, {}), repo)).toBe("there");
    expect(gitPlace(release({}, { draft: true }), repo)).toBe("draft");
    expect(gitPlace(release({}, { gone: true }), null)).toBe("gone");
  });
  it("misses only what GitHub could have been asked for", () => {
    expect(gitPlace(release({ released_at: 250 }), repo)).toBe("missing");
    expect(gitPlace(release({}), repo)).toBeNull();
    expect(gitPlace(release({}), { ...repo, past: "done" })).toBe("missing");
    expect(gitPlace(release({ released_at: 250 }), { ...repo, read_at: null })).toBeNull();
    expect(gitPlace(release({ released_at: 250 }), null)).toBeNull();
    expect(gitPlace(release({ state: "planned", released_at: null }), repo)).toBeNull();
  });
});
