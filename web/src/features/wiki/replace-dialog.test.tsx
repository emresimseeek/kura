import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PageNode, SearchResult } from "@/api/types";
import { makeWorkspace } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ReplaceDialog } from "./replace-dialog";
import { WikiContext } from "./space";

const workspace = makeWorkspace();
const page: PageNode = {
  id: "old",
  space_id: "space",
  parent_id: null,
  title: "Old recipe",
  icon: "",
  state: "published",
  rank: "a",
  archived_at: null,
  deleted_at: null,
  updated_at: 0,
  revision: 1,
  standard_missing: [],
  confirmed: null,
  replaced_by: null,
};

it("offers no draft, neither of this wiki nor of another one", async () => {
  const hit = (id: string, title: string, state: PageNode["state"]): SearchResult => ({
    kind: "page",
    id,
    title,
    state,
  });
  mockApi({
    "GET /spaces/space/pages": [
      page,
      { ...page, id: "new", title: "New recipe" },
      { ...page, id: "draft", title: "Draft recipe", state: "draft" },
    ],
    [`GET /workspaces/${workspace.id}/search`]: [
      hit("far", "Quince far away", "published"),
      hit("far-draft", "Quince draft", "draft"),
    ],
  });
  const wiki = {
    spaceId: "space",
    workspaceId: workspace.id,
    slug: workspace.slug,
    canWrite: true,
    canManage: true,
    standardsOn: false,
  };
  renderWithClient(
    <WikiContext value={wiki}>
      <ReplaceDialog page={page} onClose={() => {}} />
    </WikiContext>,
  );
  const names = () => screen.getAllByRole("option").map((option) => option.textContent);
  expect(await screen.findByRole("option", { name: "New recipe" })).toBeVisible();
  expect(names()).toEqual(["New recipe"]);

  await userEvent.setup().type(screen.getByRole("combobox"), "quince");
  expect(await screen.findByRole("option", { name: "Quince far away" })).toBeVisible();
  expect(names()).toEqual(["Quince far away"]);
});
