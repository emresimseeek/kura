import type { ComponentType } from "react";

/** A block with the language "issues", drawn as a list of what it asks for. */
export interface LiveIssuesProps {
  text: string;
  /** Too many lists on one page are not drawn, and then the text is shown. */
  isLive: boolean;
  /** Only while editing. */
  edit?: {
    change: (text: string) => void;
    /** Puts the text itself in place of the list, with the cursor in it. */
    asText: () => void;
    remove: () => void;
  };
}

export interface LiveIssues {
  Block: ComponentType<LiveIssuesProps>;
  /** The text that the command "Issues" puts in. */
  start: string;
}

/** So many lists of issues are live in one text. */
export const mostLiveIssues = 20;

export const isIssueList = (language: string | null) => language?.toLowerCase() === "issues";

/** What the selection menu hands over, for example to create an issue from the selected text. */
export interface EditorSelection {
  /** The selected text as Markdown. */
  text: string;
  /** Replaces the selection with Markdown. It may be called later, after a dialog closed. */
  replace: (markdown: string) => void;
}

/** Puts pictures into the text from outside the editor, such as from the list of files of a page. */
export interface EditorPictures {
  /** Stores the pictures among these files and puts them where the cursor is, else at the end. */
  upload: (files: File[]) => Promise<void>;
  /** Puts a picture that is stored already where the cursor is, else in a paragraph at the end. */
  insert: (picture: { url: string; name: string }) => void;
}

export interface EditorProps {
  /** Markdown in and out. */
  value: string;
  onChange?: (value: string) => void;
  /** Cmd/Ctrl+Enter. */
  onSubmit?: () => void;
  placeholder?: string;
  readOnly?: boolean;
  /** Starts with the cursor at the end of the text. */
  autoFocus?: boolean;
  /** Lower and without block controls, for comments. */
  compact?: boolean;
  /** Stores a pasted or dropped file and returns its URL and name. */
  onUpload?: (file: File) => Promise<{ url: string; name: string }>;
  /** Turns on mentions of the people, issues and pages of this workspace. */
  workspaceId?: string;
  /** Turns on the "create issue" button on selected text. */
  onSelectionAction?: (selection: EditorSelection) => void;
  /** Turns on a button beside each heading. It is told which one it is, counted from the top. */
  onHeadingLink?: (index: number) => void;
  /** Draws blocks with the language "issues" as lists. Without it they are code like any other. */
  liveIssues?: LiveIssues;
  /** Runs when the text is on screen and can be edited. */
  onReady?: () => void;
  /** Receives the way into the text while the editor is on screen, and null when it goes away. */
  onPictures?: (pictures: EditorPictures | null) => void;
}
