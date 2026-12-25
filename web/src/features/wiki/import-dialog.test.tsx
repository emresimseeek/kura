import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ImportedPage, WikiImport } from "@/api/types";
import { mockApi, problem } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ImportDialog } from "./import-dialog";

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  useNavigate: () => () => {},
}));

const imported = (path: string, parent: string | null, title: string): ImportedPage => ({
  path,
  parent,
  title,
  icon: "",
  state: "published",
  archived: false,
  page_id: null,
});

const preview: WikiImport = {
  pages: [
    imported("", null, "docs"),
    imported("Guide/", "", "Guide"),
    imported("Guide/Setup.md", "Guide/", "Setup"),
    imported("Notes.md", "", "Notes"),
  ],
  files: 2,
  page_id: null,
  missing: [{ path: "Notes.md", target: "gone.md" }],
  missing_count: 3,
  left_out: [{ path: "old.zip", reason: "unused" }],
  left_out_count: 1,
  wiki_links: 0,
  settings: 0,
  confirmed: 0,
};

const zip = new File(["PK"], "docs.zip", { type: "application/zip" });

function open(answer: unknown, pages: object[] = []) {
  const calls = mockApi({
    "GET /spaces/space/pages": pages,
    "POST /spaces/space/import": answer,
  });
  renderWithClient(<ImportDialog spaces={[{ id: "space" }]} onClose={() => {}} />);
  const fields = () =>
    calls
      .filter((call) => call.method === "POST")
      .map((call) => {
        const { file: _, ...rest } = Object.fromEntries(call.body as FormData);
        return rest;
      });
  return { user: userEvent.setup(), fields };
}

it("shows two levels of the tree, and only what was not taken", async () => {
  const { user, fields } = open(preview, [{ id: "a", title: "A", parent_id: null }]);
  await user.upload(screen.getByLabelText("Markdown or ZIP file"), zip);
  expect(await screen.findByText("Below a new page: docs")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Preview" }));

  const tree = await screen.findByRole("navigation", { name: "Pages of the import" });
  expect(screen.getByRole("status")).toHaveTextContent("4 pages, 2 files");
  expect(fields()).toEqual([{ new_page: "docs", dry_run: "true" }]);
  expect(within(tree).getByText("Guide")).toBeVisible();
  expect(within(tree).queryByText("Setup")).toBeNull();
  await user.click(within(tree).getByRole("button", { name: "Pages below Guide" }));
  expect(within(tree).getByText("Setup")).toBeVisible();

  expect(screen.queryByText(/\[\[Page\]\]/)).toBeNull();
  expect(screen.getByText("gone.md")).not.toBeVisible();
  await user.click(screen.getByRole("button", { name: "3 links lead nowhere" }));
  expect(screen.getByText("gone.md")).toBeVisible();
  expect(screen.getByText("and 2 more")).toBeVisible();

  await user.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByLabelText<HTMLInputElement>("Markdown or ZIP file").files?.[0]?.name).toBe(
    "docs.zip",
  );
});

it("moves the focus to what came, and back to the file", async () => {
  let send = (_: unknown) => {};
  const { user } = open(
    () =>
      new Promise((resolve) => {
        send = resolve;
      }),
  );
  await user.upload(screen.getByLabelText("Markdown or ZIP file"), zip);
  const button = screen.getByRole("button", { name: "Preview" });
  await vi.waitFor(() => expect(button).toBeEnabled());
  button.focus();
  await user.keyboard("{Enter}");
  await vi.waitFor(() => expect(button).toBeDisabled());
  // A browser takes the focus from a button that is disabled. jsdom leaves it there.
  button.blur();

  send(preview);
  await vi.waitFor(() => expect(screen.getByRole("status")).toHaveFocus());
  await user.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByLabelText("Markdown or ZIP file")).toHaveFocus();
});

it("puts the pages of an empty wiki at the top, and says why a file is refused", async () => {
  const { user, fields } = open(
    problem(422, "invalid", "The file is neither a ZIP nor a Markdown file"),
  );
  await user.upload(screen.getByLabelText("Markdown or ZIP file"), zip);
  await user.click(screen.getByRole("button", { name: "Preview" }));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "The file is neither a ZIP nor a Markdown file",
  );
  expect(fields()).toEqual([{ dry_run: "true" }]);
});

it("takes a Markdown file as one page without a page around it", async () => {
  const one = { ...preview, pages: [imported("Plan.md", null, "Plan")], files: 0 };
  const { user, fields } = open(one, [{ id: "a", title: "A", parent_id: null }]);
  await user.upload(
    screen.getByLabelText("Markdown or ZIP file"),
    new File(["# Plan"], "Plan.md", { type: "text/markdown" }),
  );
  expect(screen.getByRole("combobox", { name: "Place" })).toHaveTextContent("At the top level");
  await user.click(screen.getByRole("button", { name: "Preview" }));
  await screen.findByRole("status");
  expect(fields()).toEqual([{ dry_run: "true" }]);
});
