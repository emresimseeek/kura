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

it("says in words where nothing is known, and has more columns as a table", async () => {
  render(
    <Chart
      {...chart}
      labels={["Mon", "Tue"]}
      series={[{ name: "Tokens", tone: "solid", values: [30, null] }]}
      missing="Not known"
      more={[{ name: "Runs", cells: ["2 runs", "4 runs"] }]}
    />,
  );
  await userEvent.setup().click(screen.getByRole("button", { name: "Show as table" }));
  expect(screen.getByRole("row", { name: "Mon 30 2 runs" })).toBeVisible();
  expect(screen.getByRole("row", { name: "Tue Not known 4 runs" })).toBeVisible();
});
