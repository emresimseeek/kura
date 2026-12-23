import { act, fireEvent, screen } from "@testing-library/react";
import { useState } from "react";
import type { AgentState } from "@/api/types";
import { makeIssue } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { AgentActions, restAfterAction } from "./agent-actions";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

const button = (name: string) => screen.getByRole("button", { name });
const settle = (time = 0) => act(() => vi.advanceTimersByTimeAsync(time));

/** Brings another state, as if the issue had loaded again. */
let arrive = (_: AgentState) => {};

function Shown({ from }: { from: AgentState }) {
  const [state, setState] = useState(from);
  arrive = (next) => act(() => setState(next));
  return <AgentActions issueId="issue-1" state={state} />;
}

it("does not take the second click on Stop for Take back", async () => {
  const calls = mockApi({
    "POST /issues/issue-1/agent/stop": makeIssue({ agent_state: "stopped" }),
    "POST /issues/issue-1/agent/take-back": makeIssue(),
  });
  const paths = () => calls.map(({ path }) => path);
  renderWithClient(<Shown from="working" />);
  fireEvent.click(button("Stop"));
  await settle();
  // The answer is there, but not yet the issue.
  fireEvent.click(button("Stop"));
  await settle(restAfterAction - 1);
  arrive("stopped");
  await settle(restAfterAction - 1);
  fireEvent.click(button("Take back"));
  await settle();
  expect(paths()).toEqual(["/issues/issue-1/agent/stop"]);

  await settle(1);
  fireEvent.click(button("Take back"));
  await settle();
  expect(paths()).toEqual(["/issues/issue-1/agent/stop", "/issues/issue-1/agent/take-back"]);
});

it("does not offer to start an agent whose whole work is stopped", () => {
  renderWithClient(<AgentActions issueId="issue-1" state="stopped" paused />);
  expect(button("Take back")).toBeEnabled();
  expect(screen.queryByRole("button", { name: "Start again" })).toBeNull();
});
