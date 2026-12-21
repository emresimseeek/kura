import type { ChainedCommands, Editor } from "@tiptap/core";
import {
  Heading1,
  Heading2,
  Heading3,
  List,
  ListOrdered,
  ListTodo,
  type LucideIcon,
  Pilcrow,
  SquareCode,
  TextQuote,
} from "lucide-react";
import type { MessageKey } from "@/i18n";

/** A kind of paragraph that the selected text can turn into. */
export interface BlockKind {
  id:
    | "text"
    | "heading1"
    | "heading2"
    | "heading3"
    | "bullets"
    | "numbers"
    | "tasks"
    | "quote"
    | "code";
  label: MessageKey & `editor.block.${string}`;
  icon: LucideIcon;
  /** Found by these words in every language, and by the label. */
  words: string;
  isActive: (editor: Editor) => boolean;
  turnInto: (chain: ChainedCommands) => ChainedCommands;
}

const heading = (level: 1 | 2 | 3, icon: LucideIcon): BlockKind => ({
  id: `heading${level}`,
  label: `editor.block.heading${level}`,
  icon,
  words: `h${level} heading title`,
  isActive: (editor) => editor.isActive("heading", { level }),
  turnInto: (chain) => chain.setNode("heading", { level }),
});

export const blockKinds: readonly BlockKind[] = [
  {
    id: "text",
    label: "editor.block.text",
    icon: Pilcrow,
    words: "text paragraph",
    isActive: () => true,
    turnInto: (chain) => chain.clearNodes(),
  },
  heading(1, Heading1),
  heading(2, Heading2),
  heading(3, Heading3),
  {
    id: "bullets",
    label: "editor.block.bullets",
    icon: List,
    words: "bullet list ul",
    isActive: (editor) => editor.isActive("bulletList"),
    turnInto: (chain) => chain.toggleBulletList(),
  },
  {
    id: "numbers",
    label: "editor.block.numbers",
    icon: ListOrdered,
    words: "numbered ordered list ol",
    isActive: (editor) => editor.isActive("orderedList"),
    turnInto: (chain) => chain.toggleOrderedList(),
  },
  {
    id: "tasks",
    label: "editor.block.tasks",
    icon: ListTodo,
    words: "task todo check list",
    isActive: (editor) => editor.isActive("taskList"),
    turnInto: (chain) => chain.toggleTaskList(),
  },
  {
    id: "quote",
    label: "editor.block.quote",
    icon: TextQuote,
    words: "quote",
    isActive: (editor) => editor.isActive("blockquote"),
    turnInto: (chain) => chain.toggleBlockquote(),
  },
  {
    id: "code",
    label: "editor.block.code",
    icon: SquareCode,
    words: "code block",
    isActive: (editor) => editor.isActive("codeBlock"),
    turnInto: (chain) => chain.toggleCodeBlock(),
  },
];
