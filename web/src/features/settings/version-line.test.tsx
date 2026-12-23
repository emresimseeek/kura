import { render } from "@testing-library/react";
import type { VersionUpdate } from "@/api/types";
import { VersionLine } from "./version-line";

const base: VersionUpdate = {
  state: "current",
  version: "",
  url: "",
  released_at: null,
  security: false,
  checked_at: Date.UTC(2020, 0, 3, 12),
};
const url = "https://github.com/emresimseeek/kura/releases/tag/v1.9.0";
const newer: VersionUpdate = {
  ...base,
  state: "available",
  version: "1.9.0",
  url,
  released_at: Date.UTC(2020, 0, 2, 12),
};
const line = (update: VersionUpdate) => render(<VersionLine update={update} />).container;

describe("VersionLine", () => {
  it("is empty when nobody looks", () => {
    expect(line({ ...base, state: "off", checked_at: null })).toBeEmptyDOMElement();
  });

  it("says since when there is no answer", () => {
    expect(line({ ...base, state: "unknown" })).toHaveTextContent("since Jan 3, 2020");
    expect(line({ ...base, state: "unknown", checked_at: null })).toHaveTextContent("not looked");
  });

  it("leads to the notes and to the steps of the newer version", () => {
    const shown = line(newer);
    expect(shown).toHaveTextContent(/^Version 1\.9\.0 came out on Jan 2, 2020\./);
    expect([...shown.querySelectorAll("a")].map((a) => a.href)).toEqual([
      url,
      "https://github.com/emresimseeek/kura/blob/v1.9.0/docs/install.md#upgrading",
    ]);
  });

  it("begins with a security repair", () => {
    expect(line({ ...newer, security: true })).toHaveTextContent(/^A newer version repairs/);
  });
});
