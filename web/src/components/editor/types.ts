/** What the selection menu hands over, for example to create an issue from the selected text. */
export interface EditorSelection {
  /** The selected text as Markdown. */
  text: string;
  /** Replaces the selection with Markdown. It may be called later, after a dialog closed. */
  replace: (markdown: string) => void;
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
  /** Runs when the text is on screen and can be edited. */
  onReady?: () => void;
}
