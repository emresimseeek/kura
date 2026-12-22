import table from "../../../../internal/refs/testdata/headings.json";
import { headingsOf } from "./outline";

/** The server reads the same table, see internal/refs/shared_test.go. */
it.each(table)("headings: $name", ({ markdown, headings }) => {
  const found = headingsOf(markdown).map(({ level, address }) => `${level} ${address}`);
  expect(found).toEqual(headings);
});
