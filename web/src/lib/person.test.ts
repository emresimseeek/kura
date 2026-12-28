import { describe, expect, it } from "vitest";
import { creditName } from "./credit";
import { ownerMarks, personName, personOwner } from "./person";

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
          agent_type: "program",
        },
        null,
      ),
    ).toBe("Claude Code · Nora Reed");
  });

  it("marks agents that look the same, with the first name when that is enough", () => {
    const agent = (
      id: string,
      name: string,
      owner_name: string,
      program: string | null = null,
    ) => ({
      id,
      kind: "agent",
      name,
      owner_name,
      program,
    });
    const marks = ownerMarks([
      { id: "p", kind: "human", name: "Nora Reed" },
      agent("a", "Claude Code", "Nora Reed", "claude code"),
      agent("b", "Builder", "Ada Stone", "claude code"),
      agent("c", "Codex", "Nora Lane", "codex"),
      agent("d", "Tester", "Ada Stone"),
      agent("e", "tester", "Ada Stone"),
    ]);
    expect(Object.fromEntries(marks)).toEqual({
      a: { short: "Nora Reed", twin: true, sameBadge: false },
      b: { short: "Ada", twin: true, sameBadge: false },
      c: { short: "Nora Lane", twin: false, sameBadge: false },
      d: { short: "Ada", twin: false, sameBadge: false },
      e: { short: "Ada", twin: false, sameBadge: false },
    });
  });

  it("flags lookalike agents whose owners share the same single-letter badge", () => {
    const agent = (id: string, owner_name: string, program = "claude code") => ({
      id,
      kind: "agent",
      name: "Claude Code",
      owner_name,
      program,
    });
    const shared = ownerMarks([
      agent("a", "Ada Stone"),
      agent("b", "Ahmet Kaya"),
      agent("c", "Nora Reed"),
    ]);
    expect(Object.fromEntries(shared)).toEqual({
      a: { short: "Ada", twin: true, sameBadge: true },
      b: { short: "Ahmet", twin: true, sameBadge: true },
      c: { short: "Nora", twin: true, sameBadge: false },
    });

    const sameFirst = ownerMarks([agent("a", "Ada Stone"), agent("b", "Ada Kaya")]);
    expect(Object.fromEntries(sameFirst)).toEqual({
      a: { short: "Ada Stone", twin: true, sameBadge: true },
      b: { short: "Ada Kaya", twin: true, sameBadge: true },
    });

    const turkish = ownerMarks([agent("a", "ışık kaya"), agent("b", "ismail şen")], "tr");
    expect(Object.fromEntries(turkish)).toEqual({
      a: { short: "ışık", twin: true, sameBadge: false },
      b: { short: "ismail", twin: true, sameBadge: false },
    });

    const english = ownerMarks([agent("a", "ışık kaya"), agent("b", "ismail şen")], "en");
    expect(Object.fromEntries(english)).toEqual({
      a: { short: "ışık", twin: true, sameBadge: true },
      b: { short: "ismail", twin: true, sameBadge: true },
    });
  });
});
