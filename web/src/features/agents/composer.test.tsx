import { createEvent, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale, t } from "@/i18n";
import { renderWithClient } from "@/test/render";
import { AgentComposer } from "./composer";

const attachFile = vi.fn();

vi.mock("@/api/runners", () => ({
  useAttachWorkspaceFile: () => attachFile,
}));

function mockCoarsePointer(coarse: boolean) {
  vi.spyOn(window, "matchMedia").mockImplementation(
    (query: string) =>
      ({
        matches: coarse && query === "(pointer: coarse)",
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList,
  );
}

function pressKey(element: HTMLElement, init: KeyboardEventInit): KeyboardEvent {
  const event = createEvent.keyDown(element, { key: "Enter", ...init }) as KeyboardEvent;
  fireEvent(element, event);
  return event;
}

function CompactHarness({ placeholder, onSend }: { placeholder: string; onSend: () => void }) {
  const [value, setValue] = useState("");
  return (
    <AgentComposer
      workspaceId="ws-1"
      placeholder={placeholder}
      value={value}
      onChange={setValue}
      onSend={onSend}
      compact
    />
  );
}

describe("AgentComposer", () => {
  const placeholder = "Message the agent";

  beforeEach(() => {
    setLocale("en");
    attachFile.mockReset();
    mockCoarsePointer(false);
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  function renderComposer(overrides: Partial<React.ComponentProps<typeof AgentComposer>> = {}) {
    const onChange = vi.fn();
    const onSend = vi.fn();
    const view = renderWithClient(
      <AgentComposer
        workspaceId="ws-1"
        placeholder={placeholder}
        value="Hello"
        onChange={onChange}
        onSend={onSend}
        {...overrides}
      />,
    );
    const textarea = screen.getByRole("textbox", { name: placeholder });
    const sendButton = screen.getByRole("button", { name: t("agents.composer.send") });
    return { ...view, textarea, sendButton, onChange, onSend };
  }

  it("sends on plain Enter", () => {
    const { textarea, onSend } = renderComposer();
    const event = pressKey(textarea, {});
    expect(event.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(1);
  });

  it("inserts a new line on Shift+Enter without sending", () => {
    const { textarea, onSend } = renderComposer();
    const event = pressKey(textarea, { shiftKey: true });
    expect(event.defaultPrevented).toBe(false);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("sends on Ctrl+Enter", () => {
    const { textarea, onSend } = renderComposer();
    const event = pressKey(textarea, { ctrlKey: true });
    expect(event.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(1);
  });

  it("sends on Cmd+Enter", () => {
    const { textarea, onSend } = renderComposer();
    const event = pressKey(textarea, { metaKey: true });
    expect(event.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["plain Enter", {}],
    ["Ctrl+Enter", { ctrlKey: true }],
    ["Cmd+Enter", { metaKey: true }],
  ])("never sends on %s while IME is composing", (_combo, init) => {
    const { textarea, onSend } = renderComposer();
    const event = pressKey(textarea, { ...init, isComposing: true });
    expect(event.defaultPrevented).toBe(false);
    expect(onSend).not.toHaveBeenCalled();
  });

  it.each([
    ["empty text", ""],
    ["whitespace only", "   \n  "],
  ])("does not send %s", (_case, value) => {
    const { textarea, sendButton, onSend } = renderComposer({ value });
    expect(sendButton).toBeDisabled();
    expect(pressKey(textarea, {}).defaultPrevented).toBe(true);
    expect(pressKey(textarea, { ctrlKey: true }).defaultPrevented).toBe(true);
    expect(pressKey(textarea, { metaKey: true }).defaultPrevented).toBe(true);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("does not send while a message is pending", () => {
    const { textarea, sendButton, onSend } = renderComposer({ pending: true });
    expect(sendButton).toBeDisabled();
    pressKey(textarea, {});
    pressKey(textarea, { ctrlKey: true });
    pressKey(textarea, { metaKey: true });
    expect(onSend).not.toHaveBeenCalled();
  });

  it("does not send while a file is uploading, then sends once finished", async () => {
    let finishUpload: ((file: { url: string; name: string; isImage: boolean }) => void) | undefined;
    attachFile.mockReturnValueOnce(
      new Promise<{ url: string; name: string; isImage: boolean }>((resolve) => {
        finishUpload = resolve;
      }),
    );

    const { container, textarea, sendButton, onChange, onSend } = renderComposer({
      value: "Check this",
    });
    const fileInput = container.querySelector('input[type="file"]');
    expect(fileInput).toBeInstanceOf(HTMLInputElement);
    if (!(fileInput instanceof HTMLInputElement)) return;

    fireEvent.change(fileInput, {
      target: { files: [new File(["hello"], "note.txt", { type: "text/plain" })] },
    });

    await waitFor(() => {
      expect(sendButton).toBeDisabled();
    });

    pressKey(textarea, {});
    pressKey(textarea, { ctrlKey: true });
    pressKey(textarea, { metaKey: true });
    expect(onSend).not.toHaveBeenCalled();

    finishUpload?.({ url: "/files/1", name: "note.txt", isImage: false });

    await waitFor(() => {
      expect(onChange).toHaveBeenCalledWith("Check this\n[note.txt](/files/1)");
      expect(sendButton).toBeEnabled();
    });

    pressKey(textarea, {});
    expect(onSend).toHaveBeenCalledTimes(1);
  });

  it("keeps plain Enter as a new line on a coarse pointer while shortcuts and button send", async () => {
    mockCoarsePointer(true);
    const user = userEvent.setup();
    const { textarea, sendButton, onSend } = renderComposer();

    const plain = pressKey(textarea, {});
    expect(plain.defaultPrevented).toBe(false);
    expect(onSend).not.toHaveBeenCalled();

    const ctrl = pressKey(textarea, { ctrlKey: true });
    expect(ctrl.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(1);

    const meta = pressKey(textarea, { metaKey: true });
    expect(meta.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(2);

    await user.click(sendButton);
    expect(onSend).toHaveBeenCalledTimes(3);
  });

  it("types, sends with Enter, and offers attach and send buttons when compact", async () => {
    const user = userEvent.setup();
    const onSend = vi.fn();

    renderWithClient(<CompactHarness placeholder={placeholder} onSend={onSend} />);
    const textarea = screen.getByRole("textbox", { name: placeholder });
    const attachButton = screen.getByRole("button", { name: t("agents.composer.attach") });
    const sendButton = screen.getByRole("button", { name: t("agents.composer.send") });
    expect(attachButton).toBeEnabled();
    expect(sendButton).toBeDisabled();

    await user.type(textarea, "Hi");
    expect(textarea).toHaveValue("Hi");
    expect(sendButton).toBeEnabled();

    const event = pressKey(textarea, {});
    expect(event.defaultPrevented).toBe(true);
    expect(onSend).toHaveBeenCalledTimes(1);
  });
});
