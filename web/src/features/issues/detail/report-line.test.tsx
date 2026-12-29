import { render, screen } from "@testing-library/react";
import { makeDetail } from "@/test/fixtures";
import { ReportLine } from "./report-line";

describe("ReportLine", () => {
  it("renders nothing when the issue is not a report", () => {
    const { container } = render(<ReportLine issue={makeDetail()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows sender name, kind, and time on one line", () => {
    const issue = makeDetail({
      report: {
        sender_id: "sender-1",
        sender_name: "Sam Sender",
        kind: "broken",
        created_at: Date.UTC(2026, 0, 15, 8, 30),
      },
    });
    render(<ReportLine issue={issue} />);

    expect(screen.getByText("Reported by Sam Sender")).toBeInTheDocument();
    expect(screen.getByText("Broken")).toBeInTheDocument();
    expect(
      screen.getByText("Reported by Sam Sender").closest("div")?.querySelector("time"),
    ).not.toBeNull();
  });

  it("falls back to Deleted user when the sender account is gone", () => {
    const issue = makeDetail({
      report: {
        sender_id: null,
        sender_name: "",
        kind: "missing",
        created_at: Date.UTC(2026, 0, 15, 8, 30),
      },
    });
    render(<ReportLine issue={issue} />);

    expect(screen.getByText("Reported by Deleted user")).toBeInTheDocument();
    expect(screen.getByText("Missing")).toBeInTheDocument();
  });
});
