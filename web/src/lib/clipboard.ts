/** Copies a text, also one that still has to be loaded. False when the browser refused. */
export async function copyText(text: string | Promise<string>): Promise<boolean> {
  try {
    if (typeof text === "string") {
      await navigator.clipboard.writeText(text);
    } else {
      // Handed over before it is there, because Safari allows no copying after a wait.
      const content = text.then((loaded) => new Blob([loaded], { type: "text/plain" }));
      await navigator.clipboard.write([new ClipboardItem({ "text/plain": content })]);
    }
    return true;
  } catch {
    return copyWithSelection(await text);
  }
}

/** Browsers offer the clipboard only on https and localhost. A server at home often has neither. */
function copyWithSelection(text: string): boolean {
  const focused = document.activeElement;
  const area = document.createElement("textarea");
  area.value = text;
  area.readOnly = true;
  area.className = "fixed top-0 opacity-0";
  // Inside an open dialog, because a dialog takes the focus back from everything around it.
  (
    focused?.closest("[role='dialog'], [role='alertdialog'], [role='menu']") ?? document.body
  ).append(area);
  area.select();
  try {
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
    if (focused instanceof HTMLElement) focused.focus({ preventScroll: true });
  }
}
