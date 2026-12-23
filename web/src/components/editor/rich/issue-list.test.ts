import { Editor, getSchema } from "@tiptap/core";
import { closeHistory } from "@tiptap/pm/history";
import type { Node } from "@tiptap/pm/model";
import { sliceText } from "./clipboard";
import { IssueList, insertList, showList, showText } from "./issue-list";
import { samples } from "./samples";
import { contentExtensions } from "./schema";
import { contentMarkdown } from "./to-markdown";
import { ValueSync } from "./value-sync";

const extensions = [...contentExtensions(() => ""), IssueList];
const schema = getSchema(extensions);
const query = "project_id: a\nnot a filter";
const block = `\`\`\`issues\n${query}\n\`\`\``;

function open(text: string) {
  const sync = new ValueSync(text, schema);
  const editor = new Editor({ extensions, content: sync.doc.toJSON() });
  const doc = () => schema.nodeFromJSON(editor.state.doc.toJSON()) as Node;
  const names = () => editor.state.doc.content.content.map((node) => node.type.name);
  return { sync, editor, doc, names };
}

const texts = {
  ...samples,
  "lists of issues": `${block}\n\nText\n\n~~~ISSUES more words\n\nlimit:  5\n~~~\n\n\`\`\`issues\n\`\`\`\n`,
  "lists of issues in other blocks": `> ${block.replaceAll("\n", "\n> ")}\n\n- a\n  ${block.replaceAll("\n", "\n  ")}\n`,
  "a list of issues without an end": "Text\n\n```issues\nlimit: 5\n",
};

describe("lists of issues", () => {
  it.each(Object.entries(texts))("stay as they are written: %s", (_name, text) => {
    const { sync, editor, doc } = open(text);
    expect(sync.record([], sync.doc)).toBeNull();
    editor.commands.focus("end");
    expect(sync.record([], doc())).toBeNull();
    editor.destroy();
  });

  it("are one thing, whose text is only shown on request", () => {
    const { editor, names } = open(`${block}\n\nText`);
    expect(names()).toEqual(["issueList", "paragraph"]);

    showText(editor, 0);
    expect(names()).toEqual(["codeBlock", "paragraph"]);
    // However fast it runs, typing is a step of its own to undo.
    editor.view.dispatch(closeHistory(editor.state.tr));
    editor.commands.insertContent(" at all");
    expect(contentMarkdown(editor.state.doc)).toContain("not a filter at all\n```");

    // The cursor leaves it.
    editor.commands.focus("end");
    expect(names()).toEqual(["issueList", "paragraph"]);
    expect(editor.state.doc.firstChild?.attrs.text).toBe(`${query} at all`);
    editor.commands.undo();
    expect(names()).toEqual(["codeBlock", "paragraph"]);

    showList(editor, 0);
    expect(names()).toEqual(["issueList", "paragraph"]);
    editor.destroy();
  });

  it.each([
    ["Text\n\n/iss", ["paragraph", "issueList", "paragraph"]],
    ["/iss\n\nText", ["issueList", "paragraph"]],
    ["/iss\n\n***", ["issueList", "paragraph", "horizontalRule", "paragraph"]],
  ])("stay when more is typed behind a new one: %j", (text, blocks) => {
    const { editor, names } = open(text);
    const from = editor.state.doc.textBetween(0, editor.state.doc.content.size, " ").indexOf("/");
    const start = from === 0 ? 1 : from + 2;
    editor.commands.setTextSelection(start + 4);
    insertList(editor, { from: start, to: start + 4 }, "limit: 5");
    editor.view.dispatch(editor.state.tr.insertText("More"));
    expect(names()).toEqual(blocks);
    expect(contentMarkdown(editor.state.doc)).toContain("limit: 5\n```\n\nMore");
    editor.destroy();
  });

  it("are written anew only when they changed", () => {
    const { sync, editor, doc } = open("~~~issues\nlimit: 5\n~~~\n\n* a\n");
    editor.view.dispatch(editor.state.tr.setNodeAttribute(0, "text", "limit: 6"));
    expect(sync.record([], doc())).toBe("```issues\nlimit: 6\n```\n\n* a\n");
    editor.destroy();
  });

  it("are copied as Markdown", () => {
    const { editor } = open(`${block}\n\nText`);
    editor.commands.setNodeSelection(0);
    expect(sliceText(editor.state.selection.content(), editor.schema)).toBe(block);
    editor.destroy();
  });

  it("are code where nothing draws them", () => {
    const plain = getSchema(contentExtensions(() => ""));
    expect(new ValueSync(block, plain).doc.firstChild?.type.name).toBe("codeBlock");
  });
});
