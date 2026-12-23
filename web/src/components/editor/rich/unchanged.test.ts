import { Editor, getSchema } from "@tiptap/core";
import type { Node } from "@tiptap/pm/model";
import { samples } from "./samples";
import { contentExtensions } from "./schema";
import { ValueSync } from "./value-sync";

const extensions = contentExtensions(() => "");
const schema = getSchema(extensions);
const documents = import.meta.glob<string>("../../../../../{docs/*,*}.md", {
  query: "?raw",
  import: "default",
  eager: true,
});

const texts = Object.entries({ ...samples, ...documents });

/** Opens a text in an editor with everything that the editor does by itself. */
function open(text: string) {
  const sync = new ValueSync(text, schema);
  const editor = new Editor({ extensions, content: sync.doc.toJSON() });
  // The editor of the test has a schema of its own.
  const doc = () => schema.nodeFromJSON(editor.state.doc.toJSON()) as Node;
  return { sync, editor, doc };
}

it("has texts of this project to test with", () => {
  expect(Object.keys(documents).length).toBeGreaterThan(5);
});

describe("a text that is only opened stays as it is", () => {
  it.each(texts)("%s", (_name, text) => {
    const { sync, editor, doc } = open(text);
    expect(sync.record([], sync.doc)).toBeNull();
    // The editor may add an empty line for the cursor, and that changes nothing either.
    editor.commands.focus("end");
    expect(sync.record([], doc())).toBeNull();
    editor.destroy();
  });
});

describe("a paragraph that is added leaves the rest as it is", () => {
  it.each(texts.filter(([name]) => name !== "open code"))("%s", (_name, text) => {
    const { sync, editor, doc } = open(text);
    editor.commands.insertContentAt(0, {
      type: "paragraph",
      content: [{ type: "text", text: "New" }],
    });
    const written = sync.record([], doc()) ?? text;
    expect(written.startsWith("New")).toBe(true);
    // Of a text that begins with room for code, the first block may be written in another way.
    if (text.trim() && !/^\s/.test(text)) expect(written).toBe(`New\n\n${text}`);
    editor.destroy();
  });
});
