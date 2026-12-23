import { foldHeight } from "./fold";

const line = (top: number, height = 20) => ({ top, bottom: top + height });

describe("foldHeight", () => {
  it.each([
    ["nothing is cut", [line(0), line(364)], 384],
    ["a line is cut", [line(357), line(377)], 377],
    ["a line beside it is higher", [line(377), line(365, 18)], 365],
    ["what is beyond the limit", [line(364), line(400)], 384],
    ["one line is higher than the limit", [line(0, 500)], 384],
  ])("when %s", (_, lines, height) => {
    expect(foldHeight(lines, 384)).toBe(height);
  });
});
