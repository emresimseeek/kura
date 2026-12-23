import { filesOutsideText, pictureTypes } from "./files";

const files = [{ id: "a" }, { id: "b" }, { id: "c" }, { id: "d" }];

describe("filesOutsideText", () => {
  it("leaves out pictures, pictures with a chosen width and links", () => {
    const text = [
      "![Plan](/api/v1/files/a)",
      '![Small](/api/v1/files/b#width=320 "Plan")',
      "[Download](/api/v1/files/c)",
    ].join("\n\n");
    expect(filesOutsideText(files, text)).toEqual([{ id: "d" }]);
  });

  it("does not take one file for another, and ignores addresses of other things", () => {
    const text = [
      "![Plan](/api/v1/files/ab)",
      "[Other](/api/v1/files/a-1)",
      "[Issue](/i/a)",
      "![Outside](https://example.com/a)",
    ].join("\n\n");
    expect(filesOutsideText(files, text)).toEqual(files);
  });

  it("keeps every file of a text without addresses", () => {
    expect(filesOutsideText(files, "")).toEqual(files);
  });
});

it("names the picture types of the editor", () => {
  for (const type of ["image/png", "image/jpeg", "image/gif", "image/webp", "image/avif"]) {
    expect(pictureTypes.test(type)).toBe(true);
  }
  for (const type of ["image/svg+xml", "application/pdf", "text/plain"]) {
    expect(pictureTypes.test(type)).toBe(false);
  }
});
