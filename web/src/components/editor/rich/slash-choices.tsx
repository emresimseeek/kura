import type { Editor } from "@tiptap/core";
import {
  AtSign,
  FileText,
  Info,
  Lightbulb,
  ListCollapse,
  ListTodo,
  type LucideIcon,
  MessageSquareWarning,
  Minus,
  OctagonAlert,
  Paperclip,
  Table,
  TriangleAlert,
  Workflow,
} from "lucide-react";
import { t } from "@/i18n";
import { fold } from "@/lib/text";
import { type CalloutKind, calloutKinds } from "../markdown/syntax";
import { blockKinds } from "./blocks";
import { calloutPlace, setCallout } from "./callout";
import type { Choice } from "./choice-list";
import { chooseFiles, type GetContext } from "./context";
import { addFold, foldPlace } from "./fold";
import { insertList } from "./issue-list";
import { uploadFiles } from "./uploads";

/** The same signs as in content.css. */
const calloutIcons: Record<CalloutKind, LucideIcon> = {
  note: Info,
  tip: Lightbulb,
  important: MessageSquareWarning,
  warning: TriangleAlert,
  caution: OctagonAlert,
};

/** The commands that fit the place of the cursor, and the letters typed after the slash. */
export function slashChoices(query: string, editor: Editor, getContext: GetContext): Choice[] {
  const { compact, liveIssues, onUpload, workspaceId } = getContext().props;
  const inTable = editor.isActive("table");
  const all: (Choice & { words: string })[] = [];

  const add = (id: string, label: string, words: string, Icon: LucideIcon, run: Choice["run"]) => {
    all.push({ id, label, words, icon: <Icon aria-hidden="true" />, run });
  };

  if (!inTable) {
    for (const { id, label, words, icon, turnInto } of blockKinds) {
      if (compact && (id === "text" || id.startsWith("heading"))) continue;
      add(id, t(label), words, icon, (editor, range) =>
        turnInto(editor.chain().focus().deleteRange(range)).run(),
      );
    }
    if (!compact) {
      add("table", t("editor.table"), "table", Table, (editor, range) =>
        editor.chain().focus().deleteRange(range).insertTable({ rows: 3, cols: 3 }).run(),
      );
      add(
        "diagram",
        t("editor.diagram"),
        "diagram mermaid flowchart",
        Workflow,
        (editor, range) => {
          const content = [{ type: "text", text: "flowchart LR\n  A --> B" }];
          const block = { type: "codeBlock", attrs: { language: "mermaid" }, content };
          editor.chain().focus().deleteRange(range).insertContent(block).run();
        },
      );
      if (liveIssues) {
        add("issues", t("editor.issueList"), "issues list live query", ListTodo, (editor, range) =>
          insertList(editor, range, liveIssues.start),
        );
      }
      if (calloutPlace(editor.state)) {
        for (const kind of calloutKinds) {
          const words = `callout alert ${kind}`;
          add(kind, t(`editor.callout.${kind}`), words, calloutIcons[kind], (editor, range) =>
            setCallout(editor, range, kind),
          );
        }
      }
      if (foldPlace(editor.state)) {
        add("fold", t("editor.fold"), "folded details toggle collapse", ListCollapse, addFold);
      }
      add("divider", t("editor.divider"), "divider line hr", Minus, (editor, range) =>
        editor.chain().focus().deleteRange(range).setHorizontalRule().run(),
      );
    }
  }
  if (onUpload) {
    add("file", t("editor.file"), "image picture file upload", Paperclip, (editor, range) => {
      editor.chain().focus().deleteRange(range).run();
      chooseFiles((files) => void uploadFiles(editor, getContext, files));
    });
  }
  if (workspaceId) {
    // These open the next menu by typing its sign.
    add("person", t("editor.mention"), "mention person user @", AtSign, (editor, range) =>
      editor.chain().focus().insertContentAt(range, "@").run(),
    );
    add("page", t("editor.pageLink"), "page wiki link [[", FileText, (editor, range) =>
      editor.chain().focus().insertContentAt(range, "[[").run(),
    );
  }

  const text = fold(query);
  return all.filter(({ label, words }) => fold(`${label} ${words}`).includes(text));
}
