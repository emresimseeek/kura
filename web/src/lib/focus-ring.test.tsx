import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { showFocusRing, watchFocusRing } from "./focus-ring";

const ring = () => document.documentElement.dataset.focusRing;

let stop = () => {};
beforeEach(() => {
  stop = watchFocusRing();
  render(
    <>
      <button type="button">First</button>
      <button type="button">Second</button>
      <input aria-label="Title" />
      <div contentEditable suppressContentEditableWarning>
        Text
      </div>
    </>,
  );
});
afterEach(() => stop());

it("shows the ring to those who walk with Tab, until they take the pointer", async () => {
  const user = userEvent.setup();
  expect(ring()).toBe("off");
  await user.tab();
  expect(ring()).toBe("on");
  await user.click(screen.getByText("Second"));
  expect(ring()).toBe("off");
  await user.tab({ shift: true });
  expect(ring()).toBe("on");
});

it("shows no ring after Escape, a shortcut or typing, wherever the focus goes", async () => {
  const user = userEvent.setup();
  for (const keys of ["{Escape}", "{Control>}k{/Control}", "g", "{Shift>}{ArrowDown}{/Shift}"]) {
    await user.keyboard(keys);
    screen.getByText("First").focus();
    screen.getByText("Second").focus();
    expect(ring(), keys).toBe("off");
  }
  await user.type(screen.getByLabelText("Title"), "a{ArrowLeft}");
  expect(ring()).toBe("off");
});

it("shows the ring for an arrow only when it moves the focus", async () => {
  const user = userEvent.setup();
  await user.click(screen.getByText("First"));
  await user.keyboard("{ArrowRight}");
  expect(ring()).toBe("off");
  // What a group of buttons does with the key.
  screen.getByText("Second").focus();
  expect(ring()).toBe("on");
});

it("leaves Tab to a text that uses it", async () => {
  const user = userEvent.setup();
  const text = screen.getByText("Text");
  text.addEventListener("keydown", (event) => event.preventDefault());
  await user.click(text);
  await user.tab();
  expect(ring()).toBe("off");
});

it("can be asked for by keys that go from item to item", () => {
  showFocusRing();
  expect(ring()).toBe("on");
});

it("leaves no mark behind, so that the guess of the browser counts", () => {
  stop();
  expect(ring()).toBeUndefined();
});
