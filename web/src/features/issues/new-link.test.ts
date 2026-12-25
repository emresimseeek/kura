import api from "../../../../docs/api.md?raw";
import { parseNewIssueLink } from "./new-link";

describe("parseNewIssueLink", () => {
  it("takes the names it knows, also when the router read a number", () => {
    expect(parseNewIssueLink({ project: "WEB", title: 2026, due: "2030-01-07" })).toMatchObject({
      project: "WEB",
      title: "2026",
      due: "2030-01-07",
    });
  });

  it("leaves out what is empty or unknown", () => {
    const link = parseNewIssueLink({ title: " ", type: null, redirect: "/settings" });
    expect(Object.values(link).filter((value) => value !== undefined)).toEqual([]);
    expect(link).not.toHaveProperty("redirect");
  });

  it("knows the names that docs/api.md lists, and no others", () => {
    const [, rest = ""] = api.split("### Links to a filled form");
    const [table = ""] = rest.split("\n##");
    const cells = [...table.matchAll(/^\|([^|]+)\|/gm)].flatMap(([, cell]) => cell ?? []);
    const listed = cells.flatMap((cell) => [...cell.matchAll(/`(\w+)`/g)].map(([, name]) => name));
    expect(listed.sort()).toEqual(Object.keys(parseNewIssueLink({})).sort());
  });

  it("takes the first of a name that stands there twice, and all labels", () => {
    const link = parseNewIssueLink({ title: ["", "One", "Two"], labels: ["bug", 7] });
    expect(link).toMatchObject({ title: "One", labels: "bug,7" });
  });

  it("gives a text back that the router read as JSON", () => {
    expect(parseNewIssueLink({ description: { a: 1 } }).description).toBe('{"a":1}');
  });
});
