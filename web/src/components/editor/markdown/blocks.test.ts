import { parseMarkdown } from "./blocks";
import { commentsIn, outsideComments } from "./syntax";

/** How many lines are looked at to read a text, counted by what they are compared with. */
function comparisons(source: string): number {
  const test = vi.spyOn(RegExp.prototype, "test");
  parseMarkdown(source);
  const count = test.mock.calls.length;
  test.mockRestore();
  return count;
}

it("does not read the rest of a text again for each beginning of a folded part", () => {
  const start = "<details>\n<summary></summary>\n\n<!--\n```x\n-->\n";
  expect(comparisons(start.repeat(200)) / comparisons(start.repeat(100))).toBeLessThan(2.1);
});

it("does not read the rest of a text again for each comment that nothing closes", () => {
  // Reading the rest each time would take hours here.
  const open = "<!--".repeat(1_000_000);
  expect([...commentsIn(open)]).toEqual([]);
  expect(outsideComments(open).join("")).toBe(open);
  const [paragraph] = parseMarkdown(`a ${open}`);
  expect(paragraph?.block).toEqual({
    type: "paragraph",
    children: [{ type: "text", text: `a ${open}` }],
  });
});

it("tells comments from what stands around them", () => {
  const text = "a<!-- b\n--> c <!----><!--> d --> --> <!-- e";
  expect([...commentsIn(text)].map(({ 0: comment, index }) => [index, comment])).toEqual([
    [1, "<!-- b\n-->"],
    [14, "<!---->"],
    [21, "<!--> d -->"],
  ]);
  expect(outsideComments(text)).toEqual(["a", " c ", "", " -->", " <!-- e"]);
});

it("does not read a line again for each sign of a long run", () => {
  // Reading it each time would take minutes here.
  const line = `${"`".repeat(500_000)} a\``;
  expect(parseMarkdown(line).map(({ block }) => block.type)).toEqual(["paragraph"]);
});
