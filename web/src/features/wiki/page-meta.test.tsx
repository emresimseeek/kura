import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Page, StoredFile } from "@/api/types";
import { makeWorkspace } from "@/test/fixtures";
import { renderWithClient } from "@/test/render";
import { PageFiles } from "./page-meta";
import { WikiContext } from "./space";

const workspace = makeWorkspace();

const photo: StoredFile = {
  id: "photo-1",
  issue_id: null,
  page_id: "page-1",
  uploaded_by: "user-1",
  name: "sunset.png",
  mime_type: "image/png",
  size: 25 * 1024 * 1024,
  created_at: 1,
  url: "/api/v1/files/photo-1",
};

const report: StoredFile = {
  id: "doc-1",
  issue_id: null,
  page_id: "page-1",
  uploaded_by: "user-1",
  name: "report.pdf",
  mime_type: "application/pdf",
  size: 512,
  created_at: 1,
  url: "/api/v1/files/doc-1",
};

const notes: StoredFile = {
  id: "notes-1",
  issue_id: null,
  page_id: "page-1",
  uploaded_by: "user-1",
  name: "notes.txt",
  mime_type: "text/plain",
  size: 512,
  created_at: 1,
  url: "/api/v1/files/notes-1",
};

function makePage(files: StoredFile[]): Page {
  return {
    id: "page-1",
    space_id: "space-1",
    parent_id: null,
    title: "Recipe",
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
    body: "",
    template_id: null,
    created_by: "user-1",
    updated_by: "user-1",
    imported_name: null,
    created_at: 1,
    label_ids: [],
    files,
    watching: false,
    issues: [],
    linked_from: [],
  };
}

function show(
  page: Page,
  text: string,
  options: { canWrite?: boolean; onPutInText?: (file: StoredFile) => void } = {},
) {
  const wiki = {
    spaceId: "space-1",
    workspaceId: workspace.id,
    slug: workspace.slug,
    canWrite: options.canWrite ?? true,
    canManage: true,
    standardsOn: false,
  };
  return renderWithClient(
    <WikiContext value={wiki}>
      <PageFiles page={page} text={text} onPutInText={options.onPutInText} />
    </WikiContext>,
  );
}

it("shows only the files that the text does not show or link to", () => {
  show(
    makePage([photo, report, notes]),
    "![Sunset](/api/v1/files/photo-1#width=320)\n\n[Report](/api/v1/files/doc-1)",
  );
  expect(screen.queryByRole("img", { name: "sunset.png" })).toBeNull();
  expect(screen.queryByRole("link", { name: "sunset.png" })).toBeNull();
  expect(screen.queryByRole("link", { name: "report.pdf" })).toBeNull();
  expect(screen.getByRole("link", { name: "notes.txt" })).toBeVisible();
});

it("vanishes when the text shows or links to every file", () => {
  show(makePage([photo, report]), "![a](/api/v1/files/photo-1) [b](/api/v1/files/doc-1)");
  expect(screen.queryByRole("heading", { name: "Files" })).toBeNull();
  expect(screen.queryByRole("list")).toBeNull();
});

it("shows a picture as a picture, with its name, size and a way into the text", async () => {
  const put = vi.fn();
  show(makePage([photo]), "", { onPutInText: put });
  const image = screen.getByRole("img", { name: "sunset.png" });
  expect(image).toHaveAttribute("src", "/api/v1/files/photo-1");
  const link = screen.getByRole("link", { name: "sunset.png" });
  expect(link).toHaveAttribute("href", "/api/v1/files/photo-1");
  expect(link).toHaveAttribute("target", "_blank");
  expect(screen.getByText("sunset.png")).toBeVisible();
  expect(screen.getByText("25 MB")).toBeVisible();

  await userEvent.setup().click(screen.getByRole("button", { name: "Put into the text" }));
  expect(put).toHaveBeenCalledWith(photo);
  expect(screen.getByRole("button", { name: "Delete sunset.png" })).toBeVisible();
});

it("keeps other files as a download link", () => {
  show(makePage([report]), "", { onPutInText: vi.fn() });
  expect(screen.queryByRole("img")).toBeNull();
  const link = screen.getByRole("link", { name: "report.pdf" });
  expect(link).toHaveAttribute("href", "/api/v1/files/doc-1?download=1");
  expect(link).toHaveAttribute("download");
  expect(screen.getByText("512 bytes")).toBeVisible();
  expect(screen.getByRole("button", { name: "Delete report.pdf" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Put into the text" })).toBeNull();
});

it("offers no putting into the text and no deleting without the right to edit", () => {
  show(makePage([photo, report]), "", { canWrite: false, onPutInText: vi.fn() });
  expect(screen.queryByRole("button", { name: "Put into the text" })).toBeNull();
  expect(screen.queryByRole("button", { name: /^Delete / })).toBeNull();
  expect(screen.getByRole("img", { name: "sunset.png" })).toBeVisible();
  expect(screen.getByRole("link", { name: "report.pdf" })).toBeVisible();
});
