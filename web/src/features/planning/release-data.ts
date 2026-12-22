import type { IssueQuery, Release } from "@/api/types";

// What the screens of releases ask for. The router asks for the same ahead of the click.

/** The issues of one release. Archived ones are a list of their own. */
export function releaseIssuesQuery(projectId: string, id: string, archived = false): IssueQuery {
  return {
    project_id: projectId,
    release_id: [id],
    sort: "updated",
    ...(archived && { archived }),
  };
}

/** The issues that add_done puts into a release. */
export function finishedQuery(projectId: string): IssueQuery {
  return { project_id: projectId, release_id: ["none"], category: ["done"], sort: "updated" };
}

const last = "9999";

/**
 * The planned ones first, in the order in which finished issues join them: the earliest date, then
 * the place in the list of the project. Then what was released, the latest first.
 */
export function sortReleases(releases: Release[]): Release[] {
  const of = (state: Release["state"]) => releases.filter((release) => release.state === state);
  const latest = (a: Release, b: Release) =>
    (b.release_date ?? "").localeCompare(a.release_date ?? "") ||
    (b.released_at ?? 0) - (a.released_at ?? 0);
  return [
    ...of("planned").sort((a, b) => (a.release_date ?? last).localeCompare(b.release_date ?? last)),
    ...of("released").sort(latest),
    ...of("archived").sort(latest),
  ];
}

/** Versions that are out by their year, the latest first as in sortReleases. */
export function releasesByYear(released: Release[]): { year: number; releases: Release[] }[] {
  const years: { year: number; releases: Release[] }[] = [];
  for (const release of released) {
    const year = release.release_date
      ? Number(release.release_date.slice(0, 4))
      : new Date(release.released_at ?? 0).getFullYear();
    const last = years.at(-1);
    if (last?.year === year) last.releases.push(release);
    else years.push({ year, releases: [release] });
  }
  return years;
}

/** The version that goes out next. Finished issues join it by themselves where the project wants that. */
export function nextRelease(releases: Release[] | undefined): Release | undefined {
  return sortReleases(releases ?? []).find((release) => release.state === "planned");
}

const numbered = /^(\D{0,20}?)(\d+(?:\.\d+)+)(?=\s|$)/;

/**
 * A name for the version after these, or "" when they follow no pattern. It takes the same step as
 * the last time: 1.4.1 after 1.4.0 leads to 1.4.2, and 1.4.0 alone to 1.5.0.
 */
export function nextName(names: string[], year: number): string {
  if (names.length === 0) return "v1.0.0";
  const patterns = new Map<string, { prefix: string; versions: number[][] }>();
  for (const name of names) {
    const [, prefix = "", digits] = numbered.exec(name.trim()) ?? [];
    if (!digits) continue;
    const version = digits.split(".").map(Number);
    const key = `${prefix} ${version.length}`;
    const pattern = patterns.get(key) ?? { prefix, versions: [] };
    pattern.versions.push(version);
    patterns.set(key, pattern);
  }
  const [usual] = [...patterns.values()].sort((a, b) => b.versions.length - a.versions.length);
  if (!usual) return "";
  const compare = (a: number[], b: number[]) =>
    a.reduce((order, part, at) => order || (b[at] ?? 0) - part, 0);
  const [last = [], before] = usual.versions.sort(compare);
  const end = last.length - 1;
  const [first = 0] = last;
  if (end === 1 && first > 2000 && first < year) return `${usual.prefix}${year}.1`;
  const small = end === 1 || before?.every((part, at) => at === end || part === last[at]);
  const step = small ? end : end - 1;
  const next = last.map((part, at) => (at < step ? part : at === step ? part + 1 : 0));
  return `${usual.prefix}${next.join(".")}`;
}

/** The first words of release notes as one line of plain text, without headings, marks and keys. */
export function firstWords(notes: string): string {
  const parts = notes
    .slice(0, 2_000)
    .split(/\n\s*\n|\n(?=\s*(?:[-*+]|\d+[.)])\s|#)/)
    .map((part) => part.trim())
    .filter((part) => part && !part.startsWith("#") && !part.startsWith("```"))
    .map((part) =>
      part
        .replace(/^(?:[-*+]|\d+[.)]|>)\s+/, "")
        .replace(/^\[[ xX]\]\s+/, "")
        .replace(/^[A-Z][A-Z0-9]{1,9}-\d+\s+(?=\S)/, "")
        .replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
        .replace(/[*`]|__/g, "")
        .replace(/\s+/g, " "),
    );
  return parts
    .reduce((text, part) => text + (/[.!?:]$/.test(text) || !text ? " " : ". ") + part, "")
    .trim()
    .slice(0, 240);
}

/** A workflow for GitHub Actions that releases the version named like a pushed tag. */
export function releaseWorkflow(address: string, projectKey: string): string {
  return `name: Kura release
on:
  push:
    tags: ["v*"]
permissions: {}
jobs:
  kura:
    runs-on: ubuntu-24.04
    steps:
      # The tag is the name of the release in the project ${projectKey}.
      # Finished issues that are in no release join it.
      - name: Release ${projectKey} in Kura
        env:
          KURA_KEY: \${{ secrets.KURA_KEY }}
        run: |
          curl --fail-with-body -sS "${address}" \\
            -H "Authorization: Bearer $KURA_KEY" \\
            -H "Content-Type: application/json" \\
            -d "{\\"name\\": \\"$GITHUB_REF_NAME\\", \\"include_done\\": true}"
`;
}
