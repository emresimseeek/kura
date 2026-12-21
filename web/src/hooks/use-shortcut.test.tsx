import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useShortcut } from "./use-shortcut";

function Keys({ onC, onK }: { onC: () => void; onK: () => void }) {
  useShortcut("newIssue", onC);
  useShortcut("palette", onK);
  return (
    <>
      <input aria-label="Title" />
      <div role="dialog">
        <button type="button">Inside</button>
      </div>
    </>
  );
}

it("ignores plain keys in inputs and dialogs, but not Ctrl keys", async () => {
  const onC = vi.fn();
  const onK = vi.fn();
  const user = userEvent.setup();
  render(<Keys onC={onC} onK={onK} />);

  await user.keyboard("c");
  expect(onC).toHaveBeenCalledTimes(1);

  await user.keyboard("{Control>}c{/Control}{Shift>}C{/Shift}");
  await user.type(screen.getByLabelText("Title"), "c");
  await user.click(screen.getByText("Inside"));
  await user.keyboard("c");
  expect(onC).toHaveBeenCalledTimes(1);

  await user.type(screen.getByLabelText("Title"), "{Control>}k{/Control}");
  expect(onK).toHaveBeenCalledTimes(1);
});
