import { type EditorState, PluginKey } from "@tiptap/pm/state";
import { CellSelection, isInTable, selectedRect } from "@tiptap/pm/tables";
import { type Editor, useEditorState } from "@tiptap/react";
import type { BubbleMenuProps } from "@tiptap/react/menus";
import {
  AlignCenter,
  AlignLeft,
  AlignRight,
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ChevronDown,
  Trash2,
} from "lucide-react";
import { type ReactNode, useCallback } from "react";
import { IconButton } from "@/components/icon-button";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";
import { FloatingBar } from "./floating-bar";

const tableToolbarKey = new PluginKey("tableToolbar");

/** Shown for the cursor in a table. Selected text and links bring up their own bar instead. */
const shouldShow: NonNullable<BubbleMenuProps["shouldShow"]> = ({
  editor,
  element,
  view,
  state,
}) => {
  if (!view.hasFocus() && !element.contains(document.activeElement)) return false;
  if (!isInTable(state)) return false;
  const { selection } = state;
  return selection instanceof CellSelection || (selection.empty && !editor.isActive("link"));
};

type Align = "left" | "center" | "right";

/** The table, the place of the cursor in it and how that column is aligned. */
function placeOf(state: EditorState) {
  if (!isInTable(state)) return null;
  const { top, left, map, table } = selectedRect(state);
  const cell = table.nodeAt(map.map[top * map.width + left] ?? -1);
  const align: Align | null = cell?.attrs.align ?? null;
  return { inHeader: top === 0, align, columns: map.width };
}

/** Markdown aligns whole columns, so this sets every cell of the selected ones. */
function alignColumns(editor: Editor, align: Align) {
  editor
    .chain()
    .focus()
    .command(({ state, tr }) => {
      const { left, right, map, table, tableStart } = selectedRect(state);
      for (let index = 0; index < map.map.length; index += 1) {
        const column = index % map.width;
        const position = map.map[index];
        if (position === undefined || column < left || column >= right) continue;
        const cell = table.nodeAt(position);
        if (cell) tr.setNodeMarkup(tableStart + position, null, { ...cell.attrs, align });
      }
      return true;
    })
    .run();
}

const alignments = [
  { align: "left", label: "editor.alignLeft", icon: AlignLeft },
  { align: "center", label: "editor.alignCenter", icon: AlignCenter },
  { align: "right", label: "editor.alignRight", icon: AlignRight },
] as const;

export function TableToolbar({ editor }: { editor: Editor }) {
  const place = useEditorState({ editor, selector: ({ editor }) => placeOf(editor.state) });
  const anchor = useCallback(() => {
    if (!isInTable(editor.state)) return null;
    const element = editor.view.nodeDOM(selectedRect(editor.state).tableStart - 1);
    return element instanceof HTMLElement ? element : null;
  }, [editor]);

  const run = () => editor.chain().focus();
  return (
    <FloatingBar
      editor={editor}
      pluginKey={tableToolbarKey}
      label={t("editor.tableTools")}
      shouldShow={shouldShow}
      anchor={anchor}
      atStart
    >
      <BarMenu editor={editor} label={t("editor.row")}>
        {/* The first row is the header, so nothing goes above it. */}
        <DropdownMenuItem disabled={place?.inHeader} onSelect={() => run().addRowBefore().run()}>
          <ArrowUp aria-hidden="true" />
          {t("editor.rowAbove")}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => run().addRowAfter().run()}>
          <ArrowDown aria-hidden="true" />
          {t("editor.rowBelow")}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          disabled={place?.inHeader}
          onSelect={() => run().deleteRow().run()}
        >
          <Trash2 aria-hidden="true" />
          {t("editor.rowDelete")}
        </DropdownMenuItem>
      </BarMenu>
      <BarMenu editor={editor} label={t("editor.column")}>
        <DropdownMenuItem onSelect={() => run().addColumnBefore().run()}>
          <ArrowLeft aria-hidden="true" />
          {t("editor.columnLeft")}
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => run().addColumnAfter().run()}>
          <ArrowRight aria-hidden="true" />
          {t("editor.columnRight")}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        {alignments.map(({ align, label, icon: Icon }) => (
          <DropdownMenuItem
            key={align}
            aria-current={place?.align === align || undefined}
            className={cn(place?.align === align && "font-medium")}
            onSelect={() => alignColumns(editor, align)}
          >
            <Icon aria-hidden="true" />
            {t(label)}
          </DropdownMenuItem>
        ))}
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          disabled={place?.columns === 1}
          onSelect={() => run().deleteColumn().run()}
        >
          <Trash2 aria-hidden="true" />
          {t("editor.columnDelete")}
        </DropdownMenuItem>
      </BarMenu>
      <IconButton label={t("editor.tableDelete")} onClick={() => run().deleteTable().run()}>
        <Trash2 aria-hidden="true" />
      </IconButton>
    </FloatingBar>
  );
}

function BarMenu({
  editor,
  label,
  children,
}: {
  editor: Editor;
  label: string;
  children: ReactNode;
}) {
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="ghost" size="sm">
          {label}
          <ChevronDown aria-hidden="true" className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        className="w-52"
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          editor.commands.focus();
        }}
      >
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
