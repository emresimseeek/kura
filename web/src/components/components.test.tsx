import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "@/api/client";
import { makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ConfirmDialog } from "./confirm-dialog";
import { DatePicker } from "./date-picker";
import { UserPicker } from "./user-picker";

describe("ConfirmDialog", () => {
  it("waits for the typed name, shows a failure and closes only after success", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    const onConfirm = vi
      .fn()
      .mockRejectedValueOnce(new ApiError(403, "forbidden", "No"))
      .mockResolvedValueOnce(undefined);
    renderWithClient(
      <ConfirmDialog
        open
        onOpenChange={onOpenChange}
        title="Delete project"
        description="All issues are deleted."
        confirmLabel="Delete"
        confirmText="Website"
        onConfirm={onConfirm}
      />,
    );
    const button = screen.getByRole("button", { name: "Delete" });
    expect(button).toBeDisabled();
    await user.type(screen.getByLabelText("Type Website to confirm"), "Website");
    await user.click(button);
    expect(await screen.findByRole("alert")).toHaveTextContent("You do not have permission");
    expect(onOpenChange).not.toHaveBeenCalled();
    await user.click(button);
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });
});

describe("UserPicker", () => {
  it("finds a person without Turkish letters and marks agents", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const people = [
      makeUser({ id: "1", name: "Işıl Güneş", email: null }),
      makeUser({ id: "2", name: "Build Agent", kind: "agent", email: null }),
    ];
    mockApi({
      "GET /workspaces/w/members": people.map((person) => ({
        user: person,
        role: "member",
        joined_at: 0,
      })),
    });
    renderWithClient(
      <UserPicker workspaceId="w" value={null} onChange={onChange} label="Assignee" />,
    );
    await user.click(screen.getByRole("button", { name: "Assignee: Unassigned" }));
    expect(await screen.findByRole("option", { name: /Build Agent/ })).toHaveTextContent("Agent");
    await user.type(screen.getByPlaceholderText("Search people…"), "isil");
    expect(screen.queryByRole("option", { name: /Build Agent/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole("option", { name: /Işıl/ }));
    expect(onChange).toHaveBeenCalledWith("1");
  });
});

describe("DatePicker", () => {
  it("gives back a calendar date and can clear it", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    renderWithClient(<DatePicker value="2026-03-12" onChange={onChange} label="Due date" />);
    await user.click(screen.getByRole("button", { name: /Due date/ }));
    await user.click(screen.getByRole("button", { name: /March 20th/ }));
    expect(onChange).toHaveBeenLastCalledWith("2026-03-20");
    await user.click(screen.getByRole("button", { name: /Due date/ }));
    await user.click(screen.getByRole("button", { name: "Clear date" }));
    expect(onChange).toHaveBeenLastCalledWith(null);
  });
});
