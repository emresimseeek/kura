import { filtersIn, filterText, isSaved, pinnedFilters, readFilters } from "./filter-values";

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

describe("readFilters", () => {
  it("keeps days and reporters through the address, and drops what is no day", () => {
    const text = filterText({
      created_from: "2027-03-01",
      finished_to: "2027-03-05",
      reporter_id: ["!me", "none"],
    });
    expect(filtersIn(text, [])).toEqual({
      created_from: "2027-03-01",
      finished_to: "2027-03-05",
      reporter_id: ["!me", "none"],
    });
    expect(readFilters({ created_to: "tomorrow", finished_from: "2027-3-1" })).toEqual({});
  });
});
