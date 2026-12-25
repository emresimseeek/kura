import { describe, expect, it } from "vitest";
import { creditName } from "./credit";
import { personName, personOwner } from "./person";

describe("personName", () => {
  it("appends the owner only for agents with an owner name", () => {
    expect(personName({ kind: "agent", name: "Claude Code", owner_name: "Nora Reed" })).toBe(
      "Claude Code · Nora Reed",
    );
    expect(personName({ kind: "agent", name: "Claude Code", owner_name: null })).toBe(
      "Claude Code",
    );
    expect(personName({ kind: "human", name: "Nora Reed", owner_name: "Someone" })).toBe(
      "Nora Reed",
    );
    expect(
      personOwner({ kind: "human", name: "Nora Reed", owner_name: "Someone" }),
    ).toBeUndefined();
    expect(personOwner({ kind: "agent", name: "Claude Code", owner_name: "Nora Reed" })).toBe(
      "Nora Reed",
    );
  });

  it("formats agent credits with owner name", () => {
    expect(
      creditName(
        {
          id: "a1",
          kind: "agent",
          name: "Claude Code",
          owner_name: "Nora Reed",
          avatar_file_id: null,
          program: "claude code",
        },
        null,
      ),
    ).toBe("Claude Code · Nora Reed");
  });
});
