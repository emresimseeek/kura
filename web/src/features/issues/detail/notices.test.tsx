import { QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { keys } from "@/api/keys";
import { createQueryClient } from "@/api/query-client";
import { makeAccount, makeDetail, makeProjectDetail, makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import type { Lookup } from "../lookup";
import { Notices } from "./notices";

const lead = makeUser({ id: "agent-1", name: "Lead", kind: "agent", owner_id: "user-1" });
const lookup = {
  workspaceId: "ws-1",
  user: (id: string | null) => (id === lead.id ? lead : undefined),
} as Lookup;

function renderNotices(children: ReactNode) {
  const queryClient = createQueryClient();
  queryClient.setDefaultOptions({ queries: { retry: false } });
  queryClient.setQueryData(keys.account, makeAccount({ id: "user-1", name: "Ada Owner" }));
  return render(<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>);
}

describe("Notices merge hold", () => {
  it("renders release hold when agent_state and job are both null", () => {
    mockApi({
      "GET /me": makeAccount({ id: "user-1", name: "Ada Owner" }),
      "GET /reminders": [],
    });
    const issue = makeDetail({
      agent_state: null,
      job: null,
      merge_hold: {
        pr_number: 142,
        head_sha: "abcdef1234567890",
        kind: "release",
        wait_release_name: "2.5.10",
        reason: "Wait until tag ships",
        held_by: lead.id,
        held_at: Date.now() - 5 * 60_000,
        auto_tries: 0,
        max_auto_tries: 2,
      },
    });
    renderNotices(<Notices issue={issue} project={makeProjectDetail()} lookup={lookup} complete />);

    expect(
      screen.getByText(
        "Merge of PR #142 (abcdef1) is held until release 2.5.10 is out: Wait until tag ships",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText(/Held by Lead/)).toBeInTheDocument();
  });

  it("renders stopped and exhausted states without agent_state or job", () => {
    mockApi({
      "GET /me": makeAccount({ id: "user-1", name: "Ada Owner" }),
      "GET /reminders": [],
    });
    const project = makeProjectDetail();
    const { rerender } = renderNotices(
      <Notices
        issue={makeDetail({
          agent_state: null,
          job: null,
          merge_hold: {
            pr_number: 143,
            head_sha: "1234567890abcdef",
            kind: "stopped",
            auto_tries: 0,
            max_auto_tries: 2,
          },
        })}
        project={project}
        lookup={lookup}
        complete
      />,
    );
    expect(
      screen.getByText(
        "Merge of PR #143 (1234567) was stopped by a person; no automatic try will run.",
      ),
    ).toBeInTheDocument();

    const queryClient = createQueryClient();
    queryClient.setDefaultOptions({ queries: { retry: false } });
    queryClient.setQueryData(keys.account, makeAccount({ id: "user-1", name: "Ada Owner" }));
    rerender(
      <QueryClientProvider client={queryClient}>
        <Notices
          issue={makeDetail({
            agent_state: null,
            job: null,
            merge_hold: {
              pr_number: 144,
              head_sha: "fedcba9876543210",
              kind: "exhausted",
              auto_tries: 2,
              max_auto_tries: 2,
            },
          })}
          project={project}
          lookup={lookup}
          complete
        />
      </QueryClientProvider>,
    );
    expect(
      screen.getByText(
        "Merge of PR #144 (fedcba9) stopped after 2/2 automatic tries. Merge manually or push a new commit.",
      ),
    ).toBeInTheDocument();
  });
});
