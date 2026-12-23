import { Editor } from "@tiptap/core";
import { TextSelection } from "@tiptap/pm/state";
import { calloutKinds } from "../markdown/syntax";
import { calloutPlace, setCallout } from "./callout";
import { addFold, foldPlace } from "./fold";
import { contentExtensions } from "./schema";
import { ValueSync } from "./value-sync";

let editor: Editor;
let sync: ValueSync;
let value: string;

/** An editor as on a page, whose text is in value. */
function open(text: string) {
  value = text;
  editor = new Editor({
    element: document.body.appendChild(document.createElement("div")),
    extensions: contentExtensions(() => ""),
    onBeforeCreate: ({ editor }) => {
      sync = new ValueSync(text, editor.schema);
      Object.assign(editor.options, { content: sync.doc });
    },
    onTransaction: ({ editor, transaction, appendedTransactions }) => {
      const written = sync.record([transaction, ...appendedTransactions], editor.state.doc);
      if (written !== null) value = written;
    },
  });
}

afterEach(() => editor.destroy());

/** Puts the cursor behind a text. */
function cursorAfter(text: string) {
  let place = -1;
  editor.state.doc.descendants((node, position) => {
    const at = node.isTextblock ? node.textContent.indexOf(text) : -1;
    if (at >= 0 && place < 0) place = position + 1 + at + text.length;
  });
  editor.commands.command(({ tr }) => {
    tr.setSelection(TextSelection.create(tr.doc, place));
    return true;
  });
}

const press = (key: string) =>
  editor.view.someProp("handleKeyDown", (handle) =>
    handle(editor.view, new KeyboardEvent("keydown", { key })),
  );

const type = (text: string) => editor.commands.insertContent(text);

/** Ticks the checkbox with this number, as a click on it does. */
function tick(index: number) {
  const input = editor.view.dom.querySelectorAll<HTMLInputElement>("li input")[index];
  input?.click();
}

const here = () => ({ from: editor.state.selection.from, to: editor.state.selection.from });

describe("a tick on a phone", () => {
  afterEach(() => vi.restoreAllMocks());

  it("leaves the focus where it is, or the page would move and the keyboard open", () => {
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue("Android");
    open("- [ ] one\n  - [ ] two\n\n1. [x] three\n");
    const focus = vi.spyOn(editor.view.dom, "focus");
    tick(1);
    expect(value).toBe("- [ ] one\n  - [x] two\n\n1. [x] three\n");
    tick(0);
    tick(2);
    expect(value).toBe("- [x] one\n  - [x] two\n\n1. [ ] three\n");
    expect(focus).not.toHaveBeenCalled();
    expect(editor.view.hasFocus()).toBe(false);
  });
});

describe("ticks change one sign", () => {
  it.each([
    ["signs of other programs", "* [ ] a\n* [ ] b\n\n\n+ c\n", 1, "* [ ] a\n* [x] b\n\n\n+ c\n"],
    ["odd room", "-   [ ]  a\n    -  [X] b\n", 1, "-   [ ]  a\n    -  [ ] b\n"],
    ["numbers", "3) [ ] a\n4) [ ] b", 0, "3) [x] a\n4) [ ] b"],
    ["in a quote", ">- [ ] a\n>- [ ] b\n", 1, ">- [ ] a\n>- [x] b\n"],
    ["in a callout", ">[!tip]\n> * [ ] a\n", 0, ">[!tip]\n> * [x] a\n"],
    [
      "in a folded part",
      "<details>\n<summary> a </summary>\n\n* [ ] b\n\n\n</details>\n",
      0,
      "<details>\n<summary> a </summary>\n\n* [x] b\n\n\n</details>\n",
    ],
    [
      "in the second of two equal lists",
      "* [ ] a\n\nText\n\n* [ ] a\n",
      1,
      "* [ ] a\n\nText\n\n* [x] a\n",
    ],
    ["Windows lines", "* [ ] a\r\n* [ ] b\r\n", 0, "* [x] a\r\n* [ ] b\r\n"],
  ])("%s", (_name, text, index, after) => {
    open(text);
    tick(index);
    expect(value).toBe(after);
    tick(index);
    expect(value.toLowerCase()).toBe(text.toLowerCase());
  });

  it("also when words were typed in another place", () => {
    open("Text\n\n* [ ] a\n*   [ ] b\n");
    cursorAfter("Text");
    type(" more");
    tick(1);
    expect(value).toBe("Text more\n\n* [ ] a\n*   [x] b\n");
  });
});

describe("callouts", () => {
  it.each(calloutKinds)("wraps the paragraph into one: %s", (kind) => {
    open("Text");
    cursorAfter("Text");
    setCallout(editor, here(), kind);
    expect(value).toBe(`> [!${kind.toUpperCase()}]\n> Text`);
  });

  it("makes one of a quote, and a quote of one again", () => {
    open("> a\n>\n> b");
    cursorAfter("b");
    setCallout(editor, here(), "tip");
    expect(value).toBe("> [!TIP]\n> a\n>\n> b");
    const select = editor.view.dom.querySelector<HTMLSelectElement>(".callout-name select");
    if (!select) throw new Error("no list");
    select.value = "caution";
    select.dispatchEvent(new Event("change"));
    expect(value).toBe("> [!CAUTION]\n> a\n>\n> b");
    const again = editor.view.dom.querySelector<HTMLSelectElement>(".callout-name select");
    if (!again) throw new Error("no list");
    again.value = "";
    again.dispatchEvent(new Event("change"));
    expect(value).toBe("> a\n>\n> b");
    expect(editor.view.dom.querySelector(".callout-name")).toBeNull();
  });

  it("comes from the line that names it, when the line ends", () => {
    open("> [!Warning");
    cursorAfter("[!Warning");
    type("]");
    expect(value).toBe("> \\[!Warning]");
    press("Enter");
    expect(value).toBe("> [!WARNING]");
    type("Hot");
    expect(value).toBe("> [!WARNING]\n> Hot");
  });

  it("does not come from other lines", () => {
    open("> a [!NOTE]");
    cursorAfter("[!NOTE]");
    press("Enter");
    expect(editor.view.dom.querySelector("[data-kind]")).toBeNull();
  });

  it("is offered only where Markdown knows it", () => {
    for (const [text, place] of [
      ["Text", "free"],
      ["> Text", "quote"],
      ["> > Text", null],
      ["- Text", null],
      ["- > Text", null],
      ["> - Text", null],
      ["<details>\n<summary>a</summary>\n\nText\n\n</details>", "free"],
    ] as const) {
      open(text);
      cursorAfter("Text");
      expect(calloutPlace(editor.state), text).toBe(place);
      editor.destroy();
    }
    open("");
  });
});

describe("folded parts", () => {
  it("wraps the paragraph into one, with the cursor in its label", () => {
    open("Before\n\nText\n\nAfter");
    cursorAfter("Text");
    addFold(editor, here());
    type("More & <more> &amp;");
    expect(value).toBe(
      "Before\n\n<details>\n<summary>More & &lt;more> &amp;amp;</summary>\n\nText\n\n</details>\n\nAfter",
    );
    const written = value;
    editor.destroy();
    open(written);
    expect(editor.view.dom.querySelector("summary")?.textContent).toBe("More & <more> &amp;");
  });

  it("opens and closes without a change to the text", () => {
    const text =
      "<details open>\n<summary>a</summary>\n\nb\n\n</details>\n\n<details>\n<summary>c</summary>\n\nd\n\n</details>";
    open(text);
    const folds = [...editor.view.dom.querySelectorAll(".fold")];
    const isOpen = () => folds.map((fold) => fold.classList.contains("is-open"));
    expect(isOpen()).toEqual([true, false]);
    for (const fold of folds) fold.querySelector<HTMLElement>(":scope > button")?.click();
    expect(isOpen()).toEqual([false, true]);
    expect(value).toBe(text);
  });

  it("keeps how it was written when its text changes", () => {
    open("<details open>\n<summary>a</summary>\n\nText\n\n> [!NOTE]\n> b\n\n</details>");
    cursorAfter("Text");
    type(" more");
    expect(value).toBe(
      "<details open>\n<summary>a</summary>\n\nText more\n\n> [!NOTE]\n> b\n\n</details>",
    );
  });

  it("keeps its label plain, and in one line", () => {
    open("<details>\n<summary>Label</summary>\n\nText\n\n</details>");
    cursorAfter("Label");
    editor.commands.toggleBold();
    type(" more");
    editor.view.dispatch(editor.state.tr.insertText(" one\n\n- **two**"));
    expect(editor.view.dom.querySelector("summary strong")).toBeNull();
    expect(value).toBe(
      "<details>\n<summary>Label more one - **two**</summary>\n\nText\n\n</details>",
    );
  });

  it("deletes a whole sign of its label", () => {
    open("<details>\n<summary>Go 👩‍💻🚀</summary>\n\nText\n\n</details>");
    cursorAfter("👩‍💻🚀");
    press("Backspace");
    expect(value).toContain("<summary>Go 👩‍💻</summary>");
    press("Backspace");
    expect(value).toContain("<summary>Go</summary>");
  });

  it("is not offered in lists, quotes and other folded parts", () => {
    for (const [text, place] of [
      ["Text", true],
      ["- Text", false],
      ["> Text", false],
      ["<details>\n<summary>a</summary>\n\nText\n\n</details>", false],
    ] as const) {
      open(text);
      cursorAfter("Text");
      expect(foldPlace(editor.state), text).toBe(place);
      editor.destroy();
    }
    open("");
  });
});
