import type { IssueQuery, Release } from "@/api/types";

// What the screens of releases ask for. The router asks for the same ahead of the click.

/** The issues of one release. Archived ones are a list of their own. */
export function releaseIssuesQuery(projectId: string, id: string, archived = false): IssueQuery {
  return { project_id: projectId, release_id: [id], ...(archived && { archived }) };
}

/** The issues that add_done puts into a release. */
export function finishedQuery(projectId: string): IssueQuery {
  return { project_id: projectId, release_id: ["none"], category: ["done"] };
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

/** The release that finished issues join by themselves, where the project wants that. */
export function nextRelease(releases: Release[] | undefined): Release | undefined {
  return sortReleases(releases ?? []).find((release) => release.state === "planned");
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
