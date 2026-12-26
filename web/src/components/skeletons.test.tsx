import { cleanup, render, screen } from "@testing-library/react";
import { Loading } from "./skeletons";

describe("Loading", () => {
  let now = 0;
  beforeEach(() => {
    vi.spyOn(performance, "now").mockImplementation(() => now);
  });
  afterEach(() => vi.restoreAllMocks());

  const delayMs = () => Number.parseFloat(screen.getByRole("status").style.animationDelay);

  it("keeps out of sight at first, and goes on where the one before it was", () => {
    now = 10_000;
    const { rerender } = render(<Loading key="screen" />);
    expect(delayMs()).toBeGreaterThan(0);

    // The rows take the place of the whole screen, and are in sight at once.
    now = 10_500;
    rerender(<Loading key="rows" />);
    expect(delayMs()).toBeLessThanOrEqual(0);

    // Something that loads later starts anew.
    cleanup();
    now = 20_000;
    render(<Loading />);
    expect(delayMs()).toBeGreaterThan(0);
  });
});
