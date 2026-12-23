import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { ApiError } from "@/api/client";
import { makeUser } from "@/test/fixtures";
import { mockApi } from "@/test/mock-api";
import { renderWithClient } from "@/test/render";
import { ConfirmDialog } from "./confirm-dialog";
import { DatePicker } from "./date-picker";
import { Section } from "./layout";
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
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

it("a part of a part has a quieter heading than the parts", () => {
  render(
    <Section title="Tokens">
      <Section title="By week" level={3} />
    </Section>,
  );
  const quiet = "text-muted-foreground";
  expect(screen.getByRole("heading", { level: 2, name: "Tokens" })).not.toHaveClass(quiet);
  expect(screen.getByRole("heading", { level: 3, name: "By week" })).toHaveClass(quiet);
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

function Two({ open, onClose }: { open: "first" | "second" | null; onClose: () => void }) {
  return (["first", "second"] as const).map((name) => (
    <Popover key={name} open={open === name} onOpenChange={(next) => !next && onClose()}>
      <PopoverTrigger>{name}</PopoverTrigger>
      <PopoverContent aria-label={name}>
        <button type="button">In {name}</button>
      </PopoverContent>
    </Popover>
  ));
}

describe("Popover", () => {
  // The one that goes gives the focus back after the next one is there and has taken it.
  it("stays open when the one before it goes later", () => {
    vi.useFakeTimers();
    try {
      const onClose = vi.fn();
      const { rerender } = render(<Two open="first" onClose={onClose} />);
      expect(screen.getByRole("button", { name: "In first" })).toHaveFocus();
      rerender(<Two open="second" onClose={onClose} />);
      act(() => vi.runAllTimers());
      expect(screen.getByRole("button", { name: "In second" })).toHaveFocus();
      expect(onClose).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("gives the focus back to its button", () => {
    vi.useFakeTimers();
    try {
      const { rerender } = render(<Two open="first" onClose={() => {}} />);
      rerender(<Two open={null} onClose={() => {}} />);
      act(() => vi.runAllTimers());
      expect(screen.getByRole("button", { name: "first" })).toHaveFocus();
    } finally {
      vi.useRealTimers();
    }
  });
});

function MenuWithDialog() {
  const [open, setOpen] = useState(false);
  const item = <DropdownMenuItem onSelect={() => setOpen(true)}>Rename</DropdownMenuItem>;
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger>Actions</DropdownMenuTrigger>
        <DropdownMenuContent>
          {item}
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>More</DropdownMenuSubTrigger>
            <DropdownMenuSubContent>{item}</DropdownMenuSubContent>
          </DropdownMenuSub>
        </DropdownMenuContent>
      </DropdownMenu>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent aria-describedby={undefined}>
          <DialogTitle>Name</DialogTitle>
        </DialogContent>
      </Dialog>
    </>
  );
}

describe("a dialog that an item of a menu opens", () => {
  it.each([
    ["the menu", "{Enter}"],
    ["a menu in it", "{ArrowDown}{ArrowRight}{Enter}"],
  ])("gives the focus back to the button of the menu: %s", async (_name, keys) => {
    const user = userEvent.setup();
    render(<MenuWithDialog />);
    await user.tab();
    await user.keyboard("{Enter}");
    await screen.findByRole("menu");
    await user.keyboard(keys);
    await screen.findByRole("dialog", { name: "Name" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.getByRole("button", { name: "Actions" })).toHaveFocus());
  });
});

describe("DatePicker", () => {
  it("offers no day before the first or after the last one", async () => {
    const user = userEvent.setup();
    renderWithClient(
      <DatePicker
        value="2026-03-12"
        min="2026-03-10"
        max="2026-03-20"
        onChange={() => {}}
        label="Day"
      />,
    );
    await user.click(screen.getByRole("button", { name: /Day/ }));
    for (const [day, can] of [
      ["9th", false],
      ["10th", true],
      ["20th", true],
      ["21st", false],
    ] as const) {
      const button = screen.getByRole("button", { name: new RegExp(`March ${day}`) });
      expect(button.hasAttribute("disabled")).toBe(!can);
    }
  });

  it("gives back a calendar date", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    renderWithClient(<DatePicker value="2026-03-12" onChange={onChange} label="Due date" />);
    await user.click(screen.getByRole("button", { name: /Due date/ }));
    await user.click(screen.getByRole("button", { name: /March 20th/ }));
    expect(onChange).toHaveBeenLastCalledWith("2026-03-20");
  });
});
