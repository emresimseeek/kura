import type { EditorEvents } from "@tiptap/core";
import { NodeSelection, PluginKey } from "@tiptap/pm/state";
import { CellSelection } from "@tiptap/pm/tables";
import { type Editor, useEditorState } from "@tiptap/react";
import type { BubbleMenuProps } from "@tiptap/react/menus";
import {
  Bold,
  ChevronDown,
  CirclePlus,
  Code,
  ExternalLink,
  Italic,
  Link,
  Pencil,
  Strikethrough,
  Underline,
  Unlink,
} from "lucide-react";
import { useEffect, useRef } from "react";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { modKey } from "@/lib/platform";
import { cn } from "@/lib/utils";
import type { EditorProps } from "../types";
import { blockKinds } from "./blocks";
import { markdownSlice, sliceMarkdown } from "./clipboard";
import { FloatingBar } from "./floating-bar";
import { LinkForm } from "./link-form";

const toolbarKey = new PluginKey("textToolbar");

/** Shown for selected text, and for the cursor in a link. */
const shouldShow: NonNullable<BubbleMenuProps["shouldShow"]> = ({
  editor,
  element,
  view,
  state,
  from,
  to,
}) => {
  if (!view.hasFocus() && !element.contains(document.activeElement)) return false;
  const { selection } = state;
  if (selection.empty) return editor.isActive("link");
  if (selection instanceof NodeSelection || selection instanceof CellSelection) return false;
  return state.doc.textBetween(from, to, " ", " ").trim() !== "";
};

/** Shows the bar now, for example for a link in text that was only just selected. */
function showToolbar(editor: Editor) {
  editor.view.dispatch(editor.state.tr.setMeta(toolbarKey, "show"));
  editor.view.dispatch(editor.state.tr.setMeta(toolbarKey, "updatePosition"));
}

const marks = [
  { name: "bold", label: "editor.bold", shortcut: "Mod+B", icon: Bold },
  { name: "italic", label: "editor.italic", shortcut: "Mod+I", icon: Italic },
  { name: "underline", label: "editor.underline", shortcut: "Mod+U", icon: Underline },
  { name: "strike", label: "editor.strike", shortcut: "Mod+Shift+S", icon: Strikethrough },
  { name: "code", label: "editor.code", shortcut: "Mod+E", icon: Code },
] as const;

const keysOf = (shortcut: string) => shortcut.replace("Mod", modKey);

interface ToolbarProps {
  editor: Editor;
  compact: boolean;
  onSelectionAction: EditorProps["onSelectionAction"];
  onOpenLink: (href: string) => void;
  editingLink: boolean;
  setEditingLink: (editing: boolean) => void;
}

export function Toolbar(props: ToolbarProps) {
  const { editor, compact, onSelectionAction, onOpenLink, editingLink, setEditingLink } = props;
  const state = useEditorState({
    editor,
    selector: ({ editor }) => ({
      empty: editor.state.selection.empty,
      inCode: Boolean(editor.state.selection.$from.parent.type.spec.code),
      inTable: editor.isActive("table"),
      href: editor.isActive("link") ? String(editor.getAttributes("link").href ?? "") : null,
      active: marks.filter(({ name }) => editor.isActive(name)).map((mark): string => mark.name),
      kind: blockKinds.findLast((kind) => kind.isActive(editor))?.id ?? "text",
    }),
  });
  const createFrom = useSelectionAction(editor, onSelectionAction);

  const preview = state.empty && state.href;
  return (
    <FloatingBar
      editor={editor}
      pluginKey={toolbarKey}
      label={t("editor.formatting")}
      shouldShow={shouldShow}
      onHide={() => setEditingLink(false)}
    >
      {editingLink ? (
        <LinkForm editor={editor} show={showToolbar} onClose={() => setEditingLink(false)} />
      ) : preview ? (
        <>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="min-w-0 max-w-64 justify-start"
            onClick={() => onOpenLink(preview)}
          >
            <ExternalLink aria-hidden="true" />
            <span className="truncate">{preview}</span>
          </Button>
          <IconButton label={t("editor.linkEdit")} onClick={() => setEditingLink(true)}>
            <Pencil aria-hidden="true" />
          </IconButton>
          <IconButton
            label={t("editor.linkRemove")}
            onClick={() => editor.chain().focus().extendMarkRange("link").unsetLink().run()}
          >
            <Unlink aria-hidden="true" />
          </IconButton>
        </>
      ) : (
        <>
          {!compact && !state.inTable && <TurnInto editor={editor} kind={state.kind} />}
          {!state.inCode &&
            marks.map(({ name, label, shortcut, icon: Icon }) => (
              <IconButton
                key={name}
                label={t(label)}
                shortcut={keysOf(shortcut)}
                aria-pressed={state.active.includes(name)}
                className="aria-pressed:bg-accent aria-pressed:text-foreground"
                onClick={() => editor.chain().focus().toggleMark(name).run()}
              >
                <Icon aria-hidden="true" />
              </IconButton>
            ))}
          {!state.inCode && (
            <IconButton
              label={t("editor.link")}
              shortcut={keysOf("Mod+K")}
              aria-pressed={state.href !== null}
              className="aria-pressed:bg-accent aria-pressed:text-foreground"
              onClick={() => setEditingLink(true)}
            >
              <Link aria-hidden="true" />
            </IconButton>
          )}
          {createFrom && (
            <Button type="button" variant="ghost" size="sm" onClick={createFrom}>
              <CirclePlus aria-hidden="true" />
              {t("editor.createIssue")}
            </Button>
          )}
        </>
      )}
    </FloatingBar>
  );
}

function TurnInto({ editor, kind }: { editor: Editor; kind: string }) {
  const current = blockKinds.find(({ id }) => id === kind);
  if (!current) return null;
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="ghost" size="sm" aria-label={t("editor.turnInto")}>
          <current.icon aria-hidden="true" />
          <span className="max-sm:hidden">{t(current.label)}</span>
          <ChevronDown aria-hidden="true" className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        className="w-48"
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          editor.commands.focus();
        }}
      >
        {blockKinds.map(({ id, label, icon: Icon, turnInto }) => (
          <DropdownMenuItem
            key={id}
            aria-current={id === kind || undefined}
            className={cn(id === kind && "font-medium")}
            onSelect={() => {
              if (id !== kind) turnInto(editor.chain().focus()).run();
            }}
          >
            <Icon aria-hidden="true" />
            {t(label)}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** Hands the selected text over, and follows its place in the text until it is replaced. */
function useSelectionAction(editor: Editor, action: EditorProps["onSelectionAction"]) {
  const place = useRef<{ from: number; to: number } | null>(null);

  useEffect(() => {
    const follow = ({ transaction, appendedTransactions }: EditorEvents["transaction"]) => {
      for (const { mapping } of [transaction, ...appendedTransactions]) {
        if (!place.current) return;
        const from = mapping.map(place.current.from, 1);
        place.current.to = Math.max(from, mapping.map(place.current.to, -1));
        place.current.from = from;
      }
    };
    editor.on("transaction", follow);
    return () => {
      editor.off("transaction", follow);
    };
  }, [editor]);

  if (!action) return null;
  return () => {
    const { selection, schema } = editor.state;
    const text = sliceMarkdown(selection.content(), schema);
    const mine = { from: selection.from, to: selection.to };
    // Only the last selection is followed. The handles given out before do nothing.
    place.current = mine;
    action({
      text,
      replace: (markdown) => {
        if (editor.isDestroyed || place.current !== mine) return;
        place.current = null;
        const slice = markdownSlice(markdown, schema);
        editor.view.dispatch(editor.state.tr.replaceRange(mine.from, mine.to, slice));
      },
    });
  };
}
