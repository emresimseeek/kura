import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { expect, it, vi } from "vitest";
import { TextField } from "@/components/text-field";
import { renderWithClient } from "@/test/render";
import { CheckRow, Form, SelectField } from "./form";

/** Whether the browser asks before the page is closed or loaded again. */
function asks() {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

function Settings({ save }: { save: () => Promise<unknown> }) {
  const [name, setName] = useState("Rocket");
  const [on, setOn] = useState(false);
  const [icon, setIcon] = useState("box");
  return (
    <Form inline onSubmit={save} submitLabel="Save">
      <TextField label="Name" value={name} onChange={(event) => setName(event.target.value)} />
      <CheckRow label="On" checked={on} onChange={setOn} />
      <SelectField
        label="Icon"
        value={icon}
        onChange={setIcon}
        options={[
          { value: "box", label: "Box" },
          { value: "bug", label: "Bug" },
        ]}
      />
    </Form>
  );
}

it("has the browser ask while a form holds what is not saved", async () => {
  const user = userEvent.setup();
  const save = vi.fn((): Promise<unknown> => Promise.resolve());
  const { unmount } = renderWithClient(<Settings save={save} />);
  const press = () => user.click(screen.getByRole("button", { name: "Save" }));
  expect(asks()).toBe(false);

  await user.type(screen.getByLabelText("Name"), "s");
  expect(asks()).toBe(true);
  await press();
  await waitFor(() => expect(asks()).toBe(false));

  await user.click(screen.getByRole("checkbox", { name: "On" }));
  expect(asks()).toBe(true);
  let rejectSave!: (reason?: unknown) => void;
  let settled = false;
  save.mockImplementationOnce(() => {
    const promise = new Promise((_, reject) => {
      rejectSave = reject;
    });
    void promise.catch(() => {
      settled = true;
    });
    return promise;
  });
  await press();
  // Still asks while the refused save is settling.
  expect(asks()).toBe(true);
  rejectSave(new Error("offline"));
  await waitFor(() => expect(settled).toBe(true));
  expect(asks()).toBe(true);
  await press();
  await waitFor(() => expect(asks()).toBe(false));

  await user.click(screen.getByRole("combobox", { name: "Icon" }));
  await user.click(screen.getByRole("option", { name: "Bug" }));
  expect(asks()).toBe(true);
  unmount();
  expect(asks()).toBe(false);
});
