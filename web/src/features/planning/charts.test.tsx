import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Chart } from "./charts";

const chart = {
  kind: "line" as const,
  title: "Burndown",
  labelHeading: "Day",
  labels: ["Mon"],
  series: [{ name: "Left", tone: "solid" as const, values: [30] }],
};

it("keeps its note as a table, but not the unit of an axis", async () => {
  const user = userEvent.setup();
  const view = render(<Chart {...chart} note="30 points at the start" />);
  await user.click(screen.getByRole("button", { name: "Show as table" }));
  expect(screen.getByRole("table")).toBeVisible();
  expect(screen.getByText("30 points at the start")).toBeVisible();

  view.rerender(<Chart {...chart} note="in days" format={(value) => `${value} days`} />);
  expect(screen.queryByText("in days")).toBeNull();
});
