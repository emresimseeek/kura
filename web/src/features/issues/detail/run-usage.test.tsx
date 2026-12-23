import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { modelsText, RunUsage } from "./run-usage";

const line = (model: string, output: number, helper = false) => ({
  model,
  helper,
  input: 10,
  cache_write: 0,
  cache_read: 5_000_000,
  output,
});

it("names the model that used most, and each one once", () => {
  expect(modelsText([line("large", 100)])).toBe("large");
  expect(modelsText([line("large", 100), line("small", 900, true)])).toBe("small +1");
  expect(modelsText([line("large", 100), line("large", 900, true)])).toBe("large");
});

it("shows the parts of what a run used, and what its numbers leave out", async () => {
  const usage = { ...line("", 1_200_000), tokens: 1_200_010, shared: 3 };
  render(
    <RunUsage usage={{ ...usage, lines: [line("large", 1_199_990), line("small", 10, true)] }} />,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "large +1 · 1.2M tokens" }));
  const table = within(screen.getByRole("table"));
  expect(table.getByText("Helpers · small")).toBeVisible();
  expect(table.getByText("Total")).toBeVisible();
  expect(screen.getByText("1,200,010")).toBeVisible();
  expect(screen.getByText(/worked on 3 issues/)).toBeVisible();
});
