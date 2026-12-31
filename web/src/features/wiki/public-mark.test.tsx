import { screen, waitFor } from "@testing-library/react";
import { keys } from "@/api/keys";
import type { Page, Space } from "@/api/types";
import {
  instance,
  makeAccount,
  makeProject,
  makeProjectDetail,
  makeWorkspace,
} from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderApp } from "@/test/render";

const page: Page = {
  id: "page-1",
  space_id: "space-1",
  parent_id: null,
  title: "Guide",
  icon: "",
  state: "published",
  rank: "a",
  archived_at: null,
  deleted_at: null,
  updated_at: 1,
  revision: 1,
  standard_missing: [],
  confirmed: null,
  replaced_by: null,
  body: "Plug it in.",
  template_id: null,
  created_by: "user-1",
  updated_by: "user-1",
  imported_name: null,
  created_at: 1,
  label_ids: [],
  files: [],
  watching: false,
  issues: [],
  linked_from: [],
};

/** The mark beside the list of pages, and the one on the page. */
const onList = "/public/spaces/space-1";
const onPage = "/public/spaces/space-1/pages/page-1";

const marks = () =>
  screen.queryAllByRole("link", { name: "Public" }).map((link) => link.getAttribute("href"));

/** What the server says about who can read the page, when only the wiki has a switch. */
const visitors = (
  wiki: Space,
  shown: Page,
  project: { archived_at: number | null },
): Page["public"] => ({
  readable:
    wiki.public_wiki &&
    project.archived_at === null &&
    shown.state === "published" &&
    shown.archived_at === null,
  wiki: wiki.public_wiki,
  own: null,
  above: null,
});

/** Opens the page as a member who reads it, once the wiki knows whether it is public. */
async function open(options: { isPublic?: boolean; page?: Partial<Page>; archived?: number } = {}) {
  // A reader gets no editor, which these tests do not need.
  const values = { access: "read", archived_at: options.archived ?? null } as const;
  const shown = { ...page, ...options.page };
  const wiki: Space = {
    id: "space-1",
    workspace_id: "workspace-1",
    project_id: "project-1",
    name: "Website",
    public_wiki: options.isPublic ?? true,
  };
  const server = { wiki };
  mockApi({
    "GET /instance": instance,
    "GET /me": makeAccount(),
    "GET /me/notifications": { unread: 0, items: [] },
    "GET /workspaces": [makeWorkspace()],
    "GET /workspaces/workspace-1/projects": [makeProject(values)],
    "GET /projects/project-1": makeProjectDetail(values),
    "GET /workspaces/workspace-1/spaces": () => [server.wiki],
    "GET /workspaces/workspace-1/members": [],
    "GET /workspaces/workspace-1/people": [],
    "GET /workspaces/workspace-1/labels": [],
    "GET /spaces/space-1/pages": [shown],
    "GET /pages/page-1": () => ({ ...shown, public: visitors(server.wiki, shown, values) }),
    "GET /pages/page-1/comments": [],
  });
  const app = renderApp("/w/acme/p/WEB/wiki/page-1");
  await screen.findByRole("heading", { level: 1, name: "Guide" });
  await waitFor(() =>
    expect(app.queryClient.getQueryData(keys.spaces("workspace-1"))).toBeDefined(),
  );
  return { ...app, server };
}

describe("the mark of a public wiki", () => {
  it("stands on the list of pages and on a published page", async () => {
    await open();
    await waitFor(() => expect(marks()).toEqual([onList, onPage]));
  });

  it.each([
    ["a draft", { state: "draft" as const }],
    ["an archived page", { archived_at: 1 }],
  ])("is not on %s, which visitors do not get", async (_, values) => {
    await open({ page: values });
    await waitFor(() => expect(marks()).toEqual([onList]));
  });

  it("is nowhere in an archived project, which visitors do not get either", async () => {
    await open({ archived: 1 });
    expect(marks()).toEqual([]);
  });

  it("comes and goes with the message that the switch was changed", async () => {
    let socket: { onmessage?: (event: { data: string }) => void } | undefined;
    const app = open({ isPublic: false });
    // Stubbed before the screens for who is signed in are there, which connect.
    vi.stubGlobal(
      "WebSocket",
      class {
        onmessage?: (event: { data: string }) => void;
        constructor() {
          socket = this;
        }
        close() {}
      },
    );
    const { server } = await app;
    expect(marks()).toEqual([]);

    const change = (public_wiki: boolean) => {
      server.wiki = { ...server.wiki, public_wiki };
      const message = {
        kind: "space.updated",
        workspace_id: "workspace-1",
        project_id: "project-1",
      };
      socket?.onmessage?.({ data: JSON.stringify(message) });
    };
    change(true);
    await waitFor(() => expect(marks()).toEqual([onList, onPage]));
    change(false);
    await waitFor(() => expect(marks()).toEqual([]));
  });
});
