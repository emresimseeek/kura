import { mockApi, problem, undoable } from "@/test/mock-api";
import { api } from "./client";
import { canUndo, newChange, takeChange } from "./last-change";

/** An answer that comes when the test says so. */
function later(answer: unknown) {
  let arrive = () => {};
  const come = new Promise<unknown>((resolve) => {
    arrive = () => resolve(answer);
  });
  return { route: () => come, arrive };
}

const last = async () => (await takeChange())?.actions;

beforeEach(async () => {
  await takeChange();
});

it("remembers the last change that the server names, and hands it out once", async () => {
  mockApi({ "PATCH /issues/1": undoable("a", {}), "PATCH /issues/2": undoable("b", {}) });
  await api.patch("/issues/1", {});
  await api.patch("/issues/2", {});
  expect(canUndo()).toBe(true);
  expect(await last()).toEqual(["b"]);
  expect(canUndo()).toBe(false);
});

it("has nothing to take back after a later change without a name", async () => {
  mockApi({ "PATCH /issues/1": undoable("a", {}), "POST /issues/1/comments": {} });
  await api.patch("/issues/1", {});
  await api.post("/issues/1/comments", {});
  expect(canUndo()).toBe(false);
});

it("keeps it when nothing was changed since", async () => {
  mockApi({
    "PATCH /issues/1": undoable("a", {}),
    "PATCH /issues/2": problem(422, "invalid"),
    "PATCH /me/notifications": undefined,
    "POST /short-links": { code: "Abc1234", url: "http://kura.test/s/Abc1234" },
    "GET /issues/1": {},
  });
  await api.patch("/issues/1", {});
  await api.patch("/issues/2", {}).catch(() => {});
  await api.patch("/me/notifications", {});
  await api.post("/short-links", { path: "/w/acme/issue/WEB-1" });
  await api.get("/issues/1");
  expect(await last()).toEqual(["a"]);
});

it("forgets it when a later request may have changed something", async () => {
  mockApi({ "PATCH /issues/1": undoable("a", {}), "PATCH /issues/2": problem(500, "internal") });
  await api.patch("/issues/1", {});
  await api.patch("/issues/2", {}).catch(() => {});
  expect(canUndo()).toBe(false);
});

it("keeps the parts of one change together, also around another one", async () => {
  const second = later(undoable("b", {}));
  mockApi({
    "PATCH /issues/1": undoable("a", {}),
    "PATCH /issues/2": second.route,
    "POST /issues/1/comments": {},
  });
  const change = newChange();
  await api.patch("/issues/1", {}, change);
  const ends = api.patch("/issues/2", {}, change);
  await api.post("/issues/1/comments", {});
  second.arrive();
  await ends;
  expect(await last()).toEqual(["a", "b"]);
});

it("waits for a change that is on its way", async () => {
  const slow = later(undoable("b", {}));
  mockApi({ "PATCH /issues/1": undoable("a", {}), "PATCH /issues/2": slow.route });
  await api.patch("/issues/1", {});
  const ends = api.patch("/issues/2", {});
  const taken = last();
  slow.arrive();
  await ends;
  expect(await taken).toEqual(["b"]);
});
