import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Extension } from "@tiptap/core";
import { type Editor, EditorContent, useEditor, useEditorState } from "@tiptap/react";
import { Paperclip } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { peopleQuery } from "@/api/members";
import { IconButton } from "@/components/icon-button";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { contentClass, frameClass } from "../frame";
import { useIssueRefs } from "../issue-refs";
import type { EditorPictures, EditorProps } from "../types";
import { useFollow } from "../use-follow";
import { chipsKey, IssueChips } from "./chips";
import { markdownSlice, plainSlice, sliceText } from "./clipboard";
import { chooseFiles, type EditorContext } from "./context";
import { focusBar } from "./floating-bar";
import { HeadingLinks } from "./heading-links";
import { IssueList } from "./issue-list";
import { PictureToolbar } from "./picture-toolbar";
import { contentExtensions, type MentionStorage } from "./schema";
import { Suggestions } from "./suggestions";
import { TableToolbar } from "./table-toolbar";
import { Toolbar } from "./toolbar";
import { insertPicture, isUploading, Uploads, uploadFiles } from "./uploads";
import { ValueSync } from "./value-sync";
import "../content.css";

interface Latest extends EditorContext {
  follow: (href: string) => void;
}

/** Marks a change that came in as a new value, and not from typing. */
const external = "externalValue";

/** Options for an editor that lives as long as the component and reads everything else late. */
function createOptions(getLatest: () => Latest, cursor: { current: boolean }) {
  const syncs = new WeakMap<Editor, ValueSync>();

  const Keys = Extension.create({
    name: "editorKeys",
    priority: 1050,
    addKeyboardShortcuts() {
      return {
        "Mod-Enter": ({ editor }) => {
          const { onSubmit } = getLatest().props;
          if (!onSubmit) return false;
          if (isUploading(editor.state)) toast.info(t("editor.stillUploading"));
          else onSubmit();
          return true;
        },
        "Mod-k": () => getLatest().editLink(),
        "Alt-F10": ({ editor }) => focusBar(editor),
      };
    },
  });

  const { placeholder, compact, autoFocus, onHeadingLink, liveIssues } = getLatest().props;
  const onLink = (index: number) => getLatest().props.onHeadingLink?.(index);
  const placeholderText = () => getLatest().props.placeholder ?? t("editor.placeholder");

  return {
    syncs,
    options: {
      autofocus: autoFocus ? "end" : false,
      extensions: [
        ...contentExtensions(placeholderText),
        Keys,
        IssueChips,
        Uploads.configure({ getContext: getLatest }),
        Suggestions.configure({ getContext: getLatest }),
        ...(onHeadingLink ? [HeadingLinks.configure({ onLink })] : []),
        ...(liveIssues
          ? [IssueList.configure({ getLive: () => getLatest().props.liveIssues })]
          : []),
      ],
      editorProps: {
        attributes: {
          class: contentClass(compact),
          "aria-label": placeholder ?? t("editor.label"),
          "aria-multiline": "true",
        },
        clipboardTextSerializer: (slice, view) => sliceText(slice, view.state.schema),
        clipboardTextParser: (text, _context, plain, view) =>
          (plain ? plainSlice : markdownSlice)(text, view.state.schema),
        handleDOMEvents: {
          // A plain click places the cursor. With Cmd or Ctrl it opens what is under it.
          click: (_view, event) => {
            if (!(event.metaKey || event.ctrlKey) || !(event.target instanceof Element))
              return false;
            const chip = event.target.closest<HTMLElement>(".issue-chip");
            const href = event.target.closest("a")?.getAttribute("href");
            if (chip?.dataset.key) openIssue(chip.dataset.key);
            else if (href) getLatest().follow(href);
            else return false;
            event.preventDefault();
            return true;
          },
        },
      },
      onFocus: () => {
        cursor.current = true;
      },
      onBeforeCreate: ({ editor }) => {
        const sync = new ValueSync(getLatest().props.value, editor.schema);
        syncs.set(editor, sync);
        // The document is already built, so the editor has nothing left to parse.
        Object.assign(editor.options, { content: sync.doc });
      },
      onTransaction: ({ editor, transaction, appendedTransactions }) => {
        const own = transaction.getMeta(external) ? [] : [transaction];
        const changes = [...own, ...appendedTransactions];
        if (!changes.some(({ docChanged }) => docChanged)) return;
        const text = syncs.get(editor)?.record(changes, editor.state.doc);
        if (typeof text === "string") getLatest().props.onChange?.(text);
      },
    } satisfies Parameters<typeof useEditor>[0],
  };
}

export default function RichEditor(props: EditorProps) {
  const { value, compact, onUpload, workspaceId, onSelectionAction, onPictures } = props;
  const queryClient = useQueryClient();
  const follow = useFollow();
  const [editingLink, setEditingLink] = useState(false);
  /** Whether somebody has put the cursor into the text. Until then, pictures go to its end. */
  const cursor = useRef(false);
  const latest = useRef<Latest>({ props, queryClient, follow, editLink: () => false });
  const [{ options, syncs }] = useState(() => createOptions(() => latest.current, cursor));
  const editor = useEditor(options);

  useLayoutEffect(() => {
    const editLink = () => {
      const { selection } = editor.state;
      const inCode = selection.$from.parent.type.spec.code;
      if (inCode || (selection.empty && !editor.isActive("link"))) return false;
      setEditingLink(true);
      return true;
    };
    latest.current = { props, queryClient, follow, editLink };
  });

  useLayoutEffect(() => {
    const received = syncs.get(editor)?.receive(value, editor.state);
    if (received?.transaction) editor.view.dispatch(received.transaction.setMeta(external, true));
    if (typeof received?.changed === "string") latest.current.props.onChange?.(received.changed);
  }, [editor, syncs, value]);

  useEffect(() => {
    // One that waited too long for its place on the screen is replaced by another.
    if (!editor.isDestroyed) latest.current.props.onReady?.();
  }, [editor]);

  const pictures = useMemo<EditorPictures>(() => {
    const place = () =>
      cursor.current ? editor.state.selection.to : editor.state.doc.content.size;
    return {
      upload: (files) => uploadFiles(editor, () => latest.current, files, place()),
      insert: (picture) => insertPicture(editor, picture, place()),
    };
  }, [editor]);

  useEffect(() => {
    onPictures?.(pictures);
    return () => onPictures?.(null);
  }, [onPictures, pictures]);

  const issueKeys = useEditorState({
    editor,
    selector: ({ editor }) => chipsKey.getState(editor.state)?.keys ?? [],
  });
  const issues = useIssueRefs(workspaceId, issueKeys);
  useEffect(() => {
    editor.view.dispatch(editor.state.tr.setMeta(chipsKey, issues));
  }, [editor, issues]);

  const hasMentions = useEditorState({
    editor,
    selector: ({ editor }) => {
      let found = false;
      editor.state.doc.descendants((node) => {
        if (node.type.name === "mention") found = true;
        return !found;
      });
      return found;
    },
  });
  const { data: peopleList } = useQuery({
    ...peopleQuery(workspaceId ?? ""),
    enabled: Boolean(workspaceId) && hasMentions,
  });
  useEffect(() => {
    const storage = (editor.storage as unknown as { mention?: MentionStorage }).mention;
    if (!storage) return;
    storage.people = new Map(peopleList?.map((person) => [person.id, person]));
    for (const paint of storage.refresh) paint();
  }, [editor, peopleList]);

  const upload = (files: File[]) => void uploadFiles(editor, () => latest.current, files);
  return (
    <div className={frameClass(compact)}>
      <EditorContent editor={editor} />
      {compact && onUpload && (
        <div className="px-1 pb-1">
          <IconButton label={t("editor.attach")} onClick={() => chooseFiles(upload)}>
            <Paperclip aria-hidden="true" />
          </IconButton>
        </div>
      )}
      <Toolbar
        editor={editor}
        compact={compact ?? false}
        onSelectionAction={onSelectionAction}
        onOpenLink={follow}
        editingLink={editingLink}
        setEditingLink={setEditingLink}
      />
      <TableToolbar editor={editor} />
      <PictureToolbar editor={editor} />
    </div>
  );
}
