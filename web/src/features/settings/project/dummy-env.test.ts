import { parseDotEnv } from "./dummy-env";

describe("parseDotEnv", () => {
  it("parses KEY=VALUE lines, skips comments and blanks, strips export and quotes", () => {
    const input = [
      "",
      "# comment",
      "FOO=bar",
      'export BAR="hello world"',
      "BAZ='single'",
      "EMPTY=",
      "NOEQUALS",
      "FOO=updated",
      "EQ=a=b=c",
    ].join("\n");
    expect(parseDotEnv(input)).toEqual([
      { name: "FOO", value: "updated" },
      { name: "BAR", value: "hello world" },
      { name: "BAZ", value: "single" },
      { name: "EMPTY", value: "" },
      { name: "EQ", value: "a=b=c" },
    ]);
  });
});
