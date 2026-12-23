import { parseNewIssueLink } from "./new-link";

describe("parseNewIssueLink", () => {
  it("takes the names it knows, also when the router read a number", () => {
    expect(parseNewIssueLink({ project: "WEB", title: 2026, due: "2030-01-07" })).toMatchObject({
      project: "WEB",
      title: "2026",
      due: "2030-01-07",
    });
  });

  it("leaves out what is empty, twice or unknown", () => {
    const link = parseNewIssueLink({ title: " ", labels: ["a", "b"], redirect: "/settings" });
    expect(Object.values(link).filter((value) => value !== undefined)).toEqual([]);
    expect(link).not.toHaveProperty("redirect");
  });
});
