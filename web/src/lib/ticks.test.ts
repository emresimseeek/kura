import { moveTicks, onlyBoxesDiffer, saveTicks } from "./ticks";

interface Example {
  name: string;
  before: string;
  after: string;
  only: boolean;
}

/** The server reads the same table, see internal/refs/shared_test.go. The image is built without it. */
const { default: table = [] } =
  Object.values(
    import.meta.glob<{ default: Example[] }>("../../../internal/refs/testdata/ticks.json", {
      eager: true,
    }),
  )[0] ?? {};

it("has the table", () => {
  expect(table.length).toBeGreaterThan(5);
});

it.each(table)("only boxes differ: $name", ({ before, after, only }) => {
  expect(onlyBoxesDiffer(before, after)).toBe(only);
});

describe("moveTicks", () => {
  const before = "- [ ] a\n- [ ] b\n- [x] c";
  const cases = [
    [
      "the line is there",
      "- [ ] a\n- [x] b\n- [x] c",
      "New\n\n- [ ] b\n- [ ] a",
      "New\n\n- [x] b\n- [ ] a",
      false,
    ],
    ["cleared", "- [ ] a\n- [ ] b\n- [ ] c", "- [x] c\n- [ ] d", "- [ ] c\n- [ ] d", false],
    ["the line is gone", "- [x] a\n- [ ] b\n- [x] c", "- [ ] z", "- [ ] z", true],
    [
      "the line is there twice",
      "- [x] a\n- [ ] b\n- [x] c",
      "- [ ] a\n- [ ] a",
      "- [ ] a\n- [ ] a",
      true,
    ],
    [
      "somebody else ticked it too",
      "- [x] a\n- [ ] b\n- [x] c",
      "- [x] a\n- [ ] b",
      "- [x] a\n- [ ] b",
      false,
    ],
    ["one of two", "- [x] a\n- [x] b\n- [x] c", "- [ ] b", "- [x] b", true],
  ] as const;
  it.each(cases)("%s", (_name, ticked, newer, text, lost) => {
    expect(moveTicks(before, ticked, newer)).toEqual({ text, lost });
  });

  it("does not guess between equal lines", () => {
    expect(moveTicks("- [ ] a\n- [ ] a", "- [x] a\n- [ ] a", "- [ ] a")).toEqual({
      text: "- [ ] a",
      lost: true,
    });
  });
});

/** A server and the unsaved text, where every answer comes when the test says so. */
function stage(start: string) {
  const stale = new Error("stale");
  const server = { text: start, revision: 1 };
  const held: { answer: () => void; fail: (error: Error) => void }[] = [];
  let draft: { title?: string; text?: string; revision: number } | null = null;
  const moves: { text: string | null; lost: boolean }[] = [];
  const sent: string[] = [];
  const place = {
    read: () => draft,
    write: (change: typeof draft) => {
      draft = change;
    },
    save: (change: { text: string; revision: number }) => {
      sent.push(change.text);
      return new Promise<{ revision: number }>((resolve, reject) => {
        held.push({
          answer: () => {
            if (change.revision !== server.revision) return reject(stale);
            server.text = change.text;
            server.revision += 1;
            resolve({ revision: server.revision });
          },
          fail: reject,
        });
      });
    },
    isStale: (error: unknown) => error === stale,
    load: async () => ({ ...server }),
    move: (change: typeof draft, lost: boolean) => {
      draft = change;
      moves.push({ text: change?.text ?? null, lost });
    },
    onBase: () => {},
  };
  return {
    server,
    sent,
    moves,
    draft: () => draft,
    type: (text: string, title?: string) => {
      draft = { text, revision: draft?.revision ?? 1, ...(title === undefined ? {} : { title }) };
    },
    run: () => saveTicks({ text: start, revision: 1 }, place),
    /** Answers the oldest request once there is one. */
    next: async (fail?: Error) => {
      await vi.waitFor(() => expect(held.length).toBeGreaterThan(0));
      const request = held.shift();
      if (fail) request?.fail(fail);
      else request?.answer();
    },
  };
}

describe("saveTicks", () => {
  const start = "- [ ] a\n- [ ] b";

  it("saves one tick with one request", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    await page.next();
    await done;
    expect(page.server).toEqual({ text: "- [x] a\n- [ ] b", revision: 2 });
    expect(page.draft()).toBeNull();
  });

  it("sends together what is ticked while a request is on its way", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type("- [x] a\n- [x] b");
    page.type("- [ ] a\n- [x] b");
    await page.next();
    await page.next();
    await done;
    expect(page.sent).toEqual(["- [x] a\n- [ ] b", "- [ ] a\n- [x] b"]);
    expect(page.server.text).toBe("- [ ] a\n- [x] b");
    expect(page.draft()).toBeNull();
  });

  it("clears again what was taken back while the request ran", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type(start);
    await page.next();
    await page.next();
    await done;
    expect(page.server.text).toBe(start);
  });

  it("leaves words that are typed meanwhile unsaved, on top of the new version", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type("- [x] a\n- [ ] b more");
    await page.next();
    await done;
    expect(page.server.text).toBe("- [x] a\n- [ ] b");
    expect(page.draft()).toEqual({ text: "- [x] a\n- [ ] b more", revision: 2 });
  });

  it("leaves a title that is typed meanwhile unsaved", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type("- [x] a\n- [ ] b", "New title");
    await page.next();
    await done;
    expect(page.draft()).toMatchObject({ title: "New title", revision: 2 });
    expect(page.sent).toHaveLength(1);
  });

  it("sets the box again in what somebody else saved first", async () => {
    const page = stage(start);
    Object.assign(page.server, { text: `New\n\n${start}`, revision: 5 });
    page.type("- [ ] a\n- [x] b");
    const done = page.run();
    await page.next();
    await page.next();
    await done;
    expect(page.server).toEqual({ text: "New\n\n- [ ] a\n- [x] b", revision: 6 });
    expect(page.moves).toEqual([{ text: "New\n\n- [ ] a\n- [x] b", lost: false }]);
    expect(page.draft()).toBeNull();
  });

  it("says so when the line of the box is another one now", async () => {
    const page = stage(start);
    Object.assign(page.server, { text: "- [ ] other", revision: 5 });
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    await page.next();
    await done;
    expect(page.moves).toEqual([{ text: null, lost: true }]);
    expect(page.server.text).toBe("- [ ] other");
  });

  it("asks the person when words were typed and somebody else saved", async () => {
    const page = stage(start);
    Object.assign(page.server, { text: "Other", revision: 5 });
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type("- [x] a\n- [ ] b more");
    await page.next();
    await done;
    expect(page.moves).toEqual([]);
    // Still on the old version, which is what makes it a conflict.
    expect(page.draft()).toEqual({ text: "- [x] a\n- [ ] b more", revision: 1 });
  });

  it("asks about a title that was typed when somebody else saved, also without a tick left", async () => {
    const page = stage(start);
    Object.assign(page.server, { text: "Other", revision: 5 });
    page.type("- [x] a\n- [ ] b");
    const done = page.run();
    page.type(start, "New title");
    await page.next();
    await done;
    expect(page.moves).toEqual([]);
    expect(page.draft()).toEqual({ text: start, title: "New title", revision: 1 });
  });

  it("gives up after some rounds against somebody who keeps saving", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = expect(page.run()).rejects.toThrow("stale");
    for (let round = 0; round < 6; round += 1) {
      page.server.revision += 1;
      await page.next();
    }
    await done;
  });

  it("tells any other error", async () => {
    const page = stage(start);
    page.type("- [x] a\n- [ ] b");
    const done = expect(page.run()).rejects.toThrow("offline");
    await page.next(new Error("offline"));
    await done;
  });
});
