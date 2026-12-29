import { useQuery } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { IssueCode } from "@/api/types";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { useUrlsPart } from "./issue-urls";

const makeCode = (number: number) =>
  ({
    id: `change-${number}`,
    number,
    title: `Change ${number}`,
    url: `https://github.example/pull/${number}`,
    state: "merged",
    build_state: null,
    build_url: null,
    refused: null,
    url_id: null,
  }) as IssueCode;

/** As the view of an issue has it: the code comes with the issue, which is loaded again. */
function Links() {
  const issue = useQuery({
    queryKey: ["issue", "issue-1"],
    queryFn: async () => (await fetch("/api/v1/issues/issue-1")).json() as Promise<IssueCode[]>,
  });
  const { add, section } = useUrlsPart("issue-1", issue.data ?? [], true);
  return (
    <>
      {section}
      {add}
    </>
  );
}

it("hands the focus on when a pull request is taken off with the keyboard", async () => {
  let code = [10, 9, 8].map(makeCode);
  let send = () => {};
  const take = (number: number) => () =>
    new Promise<void>((resolve) => {
      send = () => {
        code = code.filter((change) => change.number !== number);
        resolve();
      };
    });
  mockApi({
    "GET /issues/issue-1": () => code,
    "GET /issues/issue-1/urls": [],
    "DELETE /changes/change-10/issues/issue-1": take(10),
    "DELETE /changes/change-9/issues/issue-1": take(9),
    "DELETE /changes/change-8/issues/issue-1": take(8),
  });
  renderWithClient(<Links />);
  const press = async (number: number) => {
    const name = `Take #${number} off this issue`;
    const button = await screen.findByRole("button", { name });
    button.focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(button).toBeDisabled());
    // A browser takes the focus from a button that is disabled, long before its row is gone.
    button.blur();
    send();
    await waitFor(() => expect(button).not.toBeInTheDocument());
  };
  await press(10);
  await waitFor(() => expect(screen.getByRole("link", { name: /Change 9/ })).toHaveFocus());
  await press(8);
  await waitFor(() => expect(screen.getByRole("link", { name: /Change 9/ })).toHaveFocus());
  await press(9);
  await waitFor(() => expect(screen.getByRole("button", { name: "Add link" })).toHaveFocus());
});

it("omits state when adding an existing pull request URL without changing its state", async () => {
  const calls = mockApi({
    "GET /issues/issue-1": [],
    "GET /issues/issue-1/urls": [
      {
        id: "u1",
        issue_id: "issue-1",
        kind: "pull_request",
        url: "https://code.example.com/pull/7",
        title: "Old title",
        state: "merged",
        created_by: null,
        created_at: 1,
      },
    ],
    "POST /issues/issue-1/urls": {
      id: "u1",
      issue_id: "issue-1",
      kind: "pull_request",
      url: "https://code.example.com/pull/7",
      title: "New title",
      state: "merged",
      created_by: null,
      created_at: 1,
    },
  });
  renderWithClient(<Links />);
  await screen.findByText("Old title");
  await userEvent.click(screen.getByRole("button", { name: "Add link" }));
  await userEvent.type(
    screen.getByLabelText("Address"),
    "https://www.code.example.com/pull/7/files/",
  );
  await userEvent.type(screen.getByLabelText("Title"), "New title{Enter}");
  await waitFor(() => expect(calls.filter((call) => call.method === "POST")).toHaveLength(1));
  expect(calls.find((call) => call.method === "POST")?.body).toEqual({
    url: "https://www.code.example.com/pull/7/files/",
    title: "New title",
    kind: "pull_request",
  });
});
