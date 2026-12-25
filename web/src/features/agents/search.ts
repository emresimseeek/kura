export type AgentTab = "talk" | "runs" | "brain" | "settings";

export interface AgentsSearch {
  agent?: string;
  tab?: AgentTab;
  job?: string;
  note?: string;
  of?: string;
  question?: string;
}

export function parseAgentsSearch(search: Record<string, unknown>): AgentsSearch {
  const str = (v: unknown) => (typeof v === "string" && v ? v : undefined);
  const tab =
    search.tab === "talk" ||
    search.tab === "runs" ||
    search.tab === "brain" ||
    search.tab === "settings"
      ? search.tab
      : undefined;
  return {
    agent: str(search.agent),
    tab,
    job: str(search.job),
    note: str(search.note),
    of: str(search.of),
    question: str(search.question),
  };
}
