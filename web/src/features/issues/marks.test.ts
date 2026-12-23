import { agentStateText } from "./marks";

it("says whether an agent waits for an answer or for approval of its plan", () => {
  expect(agentStateText("waiting", "question")).toBe("Waiting for an answer");
  expect(agentStateText("waiting", "plan")).toBe("Plan waits for approval");
  expect(agentStateText("working", null)).toBe("Working");
});
