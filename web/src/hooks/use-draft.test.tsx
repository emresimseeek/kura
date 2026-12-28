import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { ApiError, api } from "@/api/client";
import { keys } from "@/api/keys";
import type { Page } from "@/api/types";
import { usePage } from "@/api/wiki";
import { usePageDraft } from "@/features/wiki/use-page-draft";
import { clearDrafts } from "@/lib/drafts";
import { type TextChange, type TextVersion, useTextDraft } from "./use-draft";

afterEach(clearDrafts);

/** A text on a server that answers only when the test says so. */
function open(text: string, savesTicks = true) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(keys.account, { id: "me" });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  const server: TextVersion = { title: "Title", text, revision: 1 };
  const requests: { by: "ticks" | "save"; answer: () => void; fail: () => void }[] = [];
  const told: string[] = [];
  const show = () => view.rerender({ ...server });

  const save = (by: "ticks" | "save") => (change: TextChange) =>
    new Promise<{ revision: number }>((resolve, reject) => {
      requests.push({
        by,
        answer: () => {
          if (change.revision !== server.revision) {
            return reject(new ApiError(409, "stale", "stale"));
          }
          server.title = change.title ?? server.title;
          server.text = change.text ?? server.text;
          server.revision += 1;
          show();
          resolve({ revision: server.revision });
        },
        fail: () => reject(new Error("no answer")),
      });
    });
  const load = async () => {
    show();
    return { ...server };
  };

  const view = renderHook(
    (current: TextVersion) =>
      useTextDraft({
        name: "page.1",
        current,
        save: save("save"),
        reload: load,
        ticks: !savesTicks
          ? undefined
          : {
              save: save("ticks"),
              load,
              onSaved: () => told.push("saved"),
              onLost: () => told.push("lost"),
            },
      }),
    { wrapper, initialProps: { ...server } },
  );
  return {
    server,
    requests,
    told,
    now: () => view.result.current,
    do: (change: (draft: ReturnType<typeof useTextDraft>) => void) =>
      act(async () => change(view.result.current)),
    /** Answers the oldest request, and lets everything that follows from it happen. */
    answer: () => act(async () => requests.shift()?.answer()),
    fail: () => act(async () => requests.shift()?.fail()),
  };
}

const none = "- [ ] a\n- [ ] b";
const first = "- [x] a\n- [ ] b";
const both = "- [x] a\n- [x] b";

it("saves a tick at once, and never asks for it", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(first));
  expect(page.requests.map(({ by }) => by)).toEqual(["ticks"]);
  expect(page.now()).toMatchObject({ text: first, quiet: true, conflict: false });
  await page.answer();
  expect(page.now()).toMatchObject({ text: first, dirty: false, quiet: false, restarts: 0 });
  expect(page.server.text).toBe(first);
  expect(page.told).toEqual(["saved"]);
});

it("saves the ticks made meanwhile after it", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(first));
  await page.do((draft) => draft.setText(both));
  expect(page.requests).toHaveLength(1);
  await page.answer();
  expect(page.now()).toMatchObject({ text: both, quiet: true });
  await page.answer();
  expect(page.server.text).toBe(both);
  expect(page.now()).toMatchObject({ dirty: false, quiet: false });
});

it("leaves words to be saved by hand, and ticks with them", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(`${none}\n\nWords`));
  await page.do((draft) => draft.setText(`${first}\n\nWords`));
  expect(page.requests).toHaveLength(0);
  expect(page.now()).toMatchObject({ dirty: true, quiet: false });
});

it("leaves a tick to be saved by hand where it would do more than that", async () => {
  const page = open(none, false);
  await page.do((draft) => draft.setText(first));
  expect(page.requests).toHaveLength(0);
  expect(page.now()).toMatchObject({ text: first, dirty: true, quiet: false });
});

it("leaves everything to be saved by hand while the title is another one", async () => {
  const page = open(none);
  await page.do((draft) => draft.setTitle("New"));
  await page.do((draft) => draft.setText(first));
  expect(page.requests).toHaveLength(0);
});

it("asks to save words that are typed while a tick is saved", async () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: Number.POSITIVE_INFINITY, retry: false } },
  });
  queryClient.setQueryData(keys.account, { id: "me" });
  const initialPage: Page = {
    id: "page-1",
    space_id: "space-1",
    parent_id: null,
    title: "Title",
    icon: "",
    state: "published",
    rank: "a",
    archived_at: null,
    deleted_at: null,
    updated_at: 1,
    revision: 1,
    standard_missing: [],
    confirmed: null,
    replaced_by: null,
    body: none,
    template_id: null,
    created_by: "me",
    updated_by: "me",
    imported_name: null,
    created_at: 1,
    label_ids: [],
    files: [],
    watching: false,
    issues: [],
    linked_from: [],
  };
  let serverPage = initialPage;
  queryClient.setQueryData(keys.page("page-1"), serverPage);

  let finishPatch: (() => void) | undefined;
  const reloads: ((page: Page) => void)[] = [];
  const patchSpy = vi.spyOn(api, "patch").mockImplementation(
    (_path, body) =>
      new Promise<Page>((resolve) => {
        const input = body as { title?: string; body?: string; revision?: number };
        finishPatch = () => {
          serverPage = {
            ...serverPage,
            title: input.title ?? serverPage.title,
            body: input.body ?? serverPage.body,
            revision: serverPage.revision + 1,
          };
          resolve(serverPage);
        };
      }),
  );
  const getSpy = vi.spyOn(api, "get").mockImplementation(
    () =>
      new Promise<Page>((resolve) => {
        reloads.push(resolve);
      }),
  );

  try {
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
    const view = renderHook(
      () => {
        const page = usePage("page-1");
        return { page: page.data, draft: usePageDraft(page.data ?? initialPage) };
      },
      { wrapper },
    );

    await act(async () => view.result.current.draft.setText(first));
    await act(async () => view.result.current.draft.setText(`${first} words`));
    expect(view.result.current.draft).toMatchObject({ dirty: true, quiet: false });
    expect(patchSpy).toHaveBeenCalledTimes(1);

    // Resolve the tick save while the background reload of the page is still pending.
    await act(async () => {
      finishPatch?.();
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(view.result.current.page?.revision).toBe(2);
    expect(reloads).toHaveLength(1);
    expect(view.result.current.draft).toMatchObject({
      text: `${first} words`,
      dirty: true,
      conflict: false,
    });

    // The explicit save runs right away and keeps waiting for its reload.
    let done: Promise<boolean> | undefined;
    let settled = false;
    await act(async () => {
      done = view.result.current.draft.save().then((result) => {
        settled = true;
        return result;
      });
    });
    expect(patchSpy).toHaveBeenCalledTimes(2);
    await act(async () => {
      finishPatch?.();
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(settled).toBe(false);
    await act(async () => {
      for (const resolve of reloads.splice(0)) resolve(serverPage);
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(await done).toBe(true);
    expect(serverPage.body).toBe(`${first} words`);
  } finally {
    patchSpy.mockRestore();
    getSpy.mockRestore();
  }
});

it("saves by hand after the tick that is on its way", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(first));
  await page.do((draft) => draft.setText(`${first} words`));
  await page.do((draft) => void draft.save());
  expect(page.requests.map(({ by }) => by)).toEqual(["ticks"]);
  await page.answer();
  expect(page.requests.map(({ by }) => by)).toEqual(["save"]);
  await page.answer();
  expect(page.server).toMatchObject({ text: `${first} words`, revision: 3 });
  expect(page.now().dirty).toBe(false);
});

it("moves a tick into what somebody else saved, and starts the editor again", async () => {
  const page = open(none);
  Object.assign(page.server, { text: `New\n\n${none}`, revision: 7 });
  await page.do((draft) => draft.setText(first));
  await page.answer();
  expect(page.now()).toMatchObject({ text: `New\n\n${first}`, restarts: 1, conflict: false });
  await page.answer();
  expect(page.server.text).toBe(`New\n\n${first}`);
  expect(page.told).toEqual(["saved"]);
});

it("says that a box has to be ticked again when its line is gone", async () => {
  const page = open(none);
  Object.assign(page.server, { text: "- [ ] c", revision: 7 });
  await page.do((draft) => draft.setText(first));
  await page.answer();
  expect(page.now()).toMatchObject({ text: "- [ ] c", dirty: false, restarts: 1 });
  expect(page.told).toEqual(["lost"]);
});

it("keeps a tick unsaved while there is no connection", async () => {
  const page = open(none);
  onlineManager.setOnline(false);
  try {
    await page.do((draft) => draft.setText(first));
    expect(page.requests).toHaveLength(0);
    expect(page.now()).toMatchObject({ text: first, dirty: true, quiet: false });
  } finally {
    onlineManager.setOnline(true);
  }
});

it("keeps a title that was typed while a tick failed that had been taken back", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(first));
  await page.do((draft) => draft.setTitle("New title"));
  await page.do((draft) => draft.setText(none));
  await page.fail();
  expect(page.now()).toMatchObject({ title: "New title", text: none, dirty: true, quiet: false });
});

it("keeps words typed while a save is running", async () => {
  const page = open(none);
  await page.do((draft) => draft.setText(`${none}\n\nFirst`));
  await page.do((draft) => void draft.save());
  await page.do((draft) => draft.setText(`${none}\n\nFirst more`));
  await page.answer();
  expect(page.now()).toMatchObject({ text: `${none}\n\nFirst more`, dirty: true, conflict: false });
  expect(page.server).toMatchObject({ text: `${none}\n\nFirst`, revision: 2 });
});
