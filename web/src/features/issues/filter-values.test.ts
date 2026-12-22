import { isSaved, pinnedFilters, readFilters } from "./filter-values";

describe("pinnedFilters", () => {
  it("leaves out finished issues like the count of the server", () => {
    expect(pinnedFilters({ query: { priority: "high" } })).toEqual({
      priority: ["high"],
      category: ["!done"],
    });
  });

  it("keeps what the filter says about the status", () => {
    expect(pinnedFilters({ query: { category: "done" } })).toEqual({ category: ["done"] });
    expect(pinnedFilters({ query: { status_id: "s" } })).toEqual({ status_id: ["s"] });
  });

  it("is still the filter that was saved", () => {
    const saved = { query: { priority: "high", project_id: "a,b" } };
    expect(isSaved(saved, readFilters(saved.query))).toBe(true);
    expect(isSaved(saved, pinnedFilters(saved))).toBe(true);
    expect(isSaved(saved, { priority: ["high"] })).toBe(false);
  });
});
