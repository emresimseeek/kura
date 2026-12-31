import type { PageNode } from "@/api/types";
import { becomesPublic, type Place } from "./tree-data";

const page = (id: string, parent: string | null, values: Partial<PageNode> = {}): PageNode => ({
  id,
  space_id: "space-1",
  parent_id: parent,
  title: id,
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
  ...values,
});

const open = page("open", null, { is_public: true, public_below: true });
const closed: Place = { wikiPublic: false, parent: undefined };
const below: Place = { wikiPublic: false, parent: open };

describe("a move that publishes", () => {
  it.each([
    ["a published page below a public one", [page("moved", null)], closed, below, true],
    [
      "a page into a public wiki",
      [page("moved", null)],
      closed,
      { ...closed, wikiPublic: true },
      true,
    ],
    [
      "a draft with a published page below",
      [page("moved", null, { state: "draft" }), page("child", "moved")],
      closed,
      below,
      true,
    ],
    ["a draft alone", [page("moved", null, { state: "draft" })], closed, below, false],
    [
      "a page that is public already",
      [page("moved", null, { is_public: true })],
      closed,
      below,
      false,
    ],
    ["a page between public places", [page("moved", "open")], below, below, false],
    ["a page to a private place", [page("moved", null)], closed, closed, false],
  ])("asks for %s: %#", (_, moved, from, to, asks) => {
    expect(becomesPublic([open, ...moved], "moved", from, to)).toBe(asks);
  });
});
