import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense } from "react";
import { forgetBuild } from "@/api/app-build";
import { ErrorState } from "@/components/error-state";
import { NewVersionLine } from "@/components/new-version";
import { PartBoundary } from "@/components/part-boundary";
import { mockApi, problem } from "@/test/mock-api";
import { lazyPart } from "./lazy-part";

const failure = () =>
  new TypeError("Failed to fetch dynamically imported module: http://kura.test/assets/x-1.js");

beforeEach(() => {
  const meta = document.createElement("meta");
  meta.name = "app-build";
  meta.content = "a";
  document.head.append(meta);
  // React reports what a boundary catches.
  vi.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => {
  document.querySelector('meta[name="app-build"]')?.remove();
  forgetBuild();
  // The router writes here before it loads the page again by itself.
  expect(sessionStorage).toHaveLength(0);
  vi.restoreAllMocks();
});

async function show(load: () => Promise<{ default: () => string }>) {
  const Part = lazyPart(load);
  const app = (
    <>
      <PartBoundary failed={(error, retry) => <ErrorState error={error} onRetry={retry} />}>
        <Suspense fallback="Loading">
          <Part />
        </Suspense>
      </PartBoundary>
      <NewVersionLine />
    </>
  );
  // A part that waits goes on only when React is told to wait with it.
  await act(async () => render(app));
}

const reload = () => screen.findByRole("button", { name: "Reload" });

describe("lazyPart", () => {
  it("offers the new version once, in place of the part, when the server has another build", async () => {
    mockApi({ "GET /instance": { build: "b" } });
    await show(() => Promise.reject(failure()));
    expect(await reload()).toBeInTheDocument();
    expect(document.querySelector("[data-version-line]")).toBeNull();
    expect(document.querySelector("[aria-live]")).toHaveTextContent("A new version is ready");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("does so too when the file is gone though the server names the same build", async () => {
    mockApi({ "GET /instance": { build: "a" }, "HEAD /assets/x-1.js": problem(404, "not_found") });
    await show(() => Promise.reject(failure()));
    expect(await reload()).toBeInTheDocument();
  });

  it("does so too when there is something else in place of the script", async () => {
    mockApi({ "GET /instance": { build: "a" }, "HEAD /assets/x-1.js": {} });
    await show(() => Promise.reject(failure()));
    expect(await reload()).toBeInTheDocument();
  });

  it("says that the server is away, and loads the part with the next try", async () => {
    vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
    let away = true;
    await show(() =>
      away ? Promise.reject(failure()) : Promise.resolve({ default: () => "Here" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("could not be reached");
    expect(screen.queryByRole("button", { name: "Reload" })).not.toBeInTheDocument();
    away = false;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Here")).toBeInTheDocument();
  });

  it("leaves a mistake in the code what it is", async () => {
    mockApi({ "GET /instance": { build: "b" } });
    await show(() => Promise.reject(new TypeError("x is undefined")));
    expect(await screen.findByRole("alert")).toHaveTextContent("stopped working");
  });
});
