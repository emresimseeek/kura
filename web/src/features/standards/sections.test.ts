import { checkedSection, fillSection, missingSections, noStandard, openBoxes } from "./sections";

const standard = {
  ...noStandard,
  body: "### What to do\n\n### How it was checked\n",
  sections: [
    { heading: "What to do", required: true, guidance: "" },
    { heading: "How it was checked", required: false, guidance: "" },
  ],
};
const without = { ...standard, sections: standard.sections.slice(0, 1) };

describe("checkedSection", () => {
  it.each([
    ["the one of the standard", standard, "", "How it was checked"],
    ["the one of the text", without, "# NASIL kontrol edildi?\n", "NASIL kontrol edildi?"],
    ["a new one", without, "Nothing yet\n", "Said here"],
  ])("takes %s", (_name, asked, text, heading) => {
    expect(checkedSection(text, asked, "Said here").heading).toBe(heading);
  });

  it.each([
    ["at the end", "## What to do\n\nIt", "## What to do\n\nIt\n\n## New\n\nBy hand\n"],
    [
      "where the heading waits",
      "## How it was checked\n\n## Other\n",
      "## How it was checked\n\nBy hand\n\n## Other\n",
    ],
    [
      "in the folded part it stands in",
      "<details>\n<summary>Proof</summary>\n\n## How it was checked\n\n</details>\n\nMore\n",
      "<details>\n<summary>Proof</summary>\n\n## How it was checked\n\nBy hand\n\n</details>\n\nMore\n",
    ],
  ])("is filled %s", (_name, text, filled) => {
    const { heading, standard: asked } = checkedSection(text, without, "New");
    expect(fillSection(text, asked, heading, "By hand")).toBe(filled);
  });
});

describe("missingSections", () => {
  const asked = [{ heading: "How it was checked", required: true, guidance: "" }];
  it.each([
    ["an empty folded part", "## How it was checked\n\n<details>\n\n</details>\n", 1],
    ["an empty callout", "## How it was checked\n\n> [!NOTE]\n", 1],
    ["a callout with text", "## How it was checked\n\n> [!NOTE]\n> By hand\n", 0],
    [
      "text below the folded part around the heading",
      "<details>\n<summary>Proof</summary>\n\n## How it was checked\n\n</details>\n\nMore\n",
      1,
    ],
  ])("reads %s", (_name, text, count) => {
    expect(missingSections(text, asked)).toHaveLength(count);
  });
});

describe("openBoxes", () => {
  it.each([
    ["no boxes", "- one\n- two\n", 0],
    ["ticked ones", "- [x] one\n- [X] two\n", 0],
    ["open ones, also inside others", "- [x] one\n  - [ ] part\n- [ ] two\n\n> - [ ] three\n", 3],
    [
      "those in callouts and folded parts",
      "> [!TIP]\n> - [ ] one\n\n<details>\n<summary>More</summary>\n\n- [ ] two\n\n</details>\n",
      2,
    ],
    ["code", "```\n- [ ] one\n```\n", 0],
  ])("counts %s", (_name, text, count) => {
    expect(openBoxes(text)).toBe(count);
  });
});
