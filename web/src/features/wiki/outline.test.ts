import { headingsOf } from "./outline";

interface Example {
  name: string;
  markdown: string;
  headings: string[];
}

/** The server reads the same table, see internal/refs/shared_test.go. The image is built without it. */
const { default: table = [] } =
  Object.values(
    import.meta.glob<{ default: Example[] }>("../../../../internal/refs/testdata/headings.json", {
      eager: true,
    }),
  )[0] ?? {};

it("has the table", () => {
  expect(table.length).toBeGreaterThan(5);
});

it.each(table)("headings: $name", ({ markdown, headings }) => {
  const found = headingsOf(markdown).map(({ level, address }) => `${level} ${address}`);
  expect(found).toEqual(headings);
});
