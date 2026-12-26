import { shift } from "@floating-ui/dom";
import { type Editor, Extension, type Range } from "@tiptap/core";
import { PluginKey } from "@tiptap/pm/state";
import { ReactRenderer } from "@tiptap/react";
import {
  exitSuggestion,
  Suggestion,
  type SuggestionOptions,
  type SuggestionProps,
} from "@tiptap/suggestion";
import { FileText } from "lucide-react";
import { accountQuery } from "@/api/account";
import { membersQuery } from "@/api/members";
import { searchQuery } from "@/api/planning";
import { UserAvatar } from "@/components/user-avatar";
import { t } from "@/i18n";
import { errorMessage } from "@/lib/errors";
import { groupUsers, isProgramAgent, isRunnerAgent, personName } from "@/lib/person";
import { fold } from "@/lib/text";
import { type Choice, ChoiceList, type ChoiceListProps, choiceId } from "./choice-list";
import { type GetContext, isInCode, onEscape } from "./context";
import { slashChoices } from "./slash-choices";

interface Menu {
  name: string;
  char: string;
  title: () => string;
  /** Names and titles have spaces in them, commands do not. */
  spaces?: boolean;
  /** What may stand before the sign. Null for anything. */
  after: string[] | null;
  debounce?: number;
  /** Text to show while nothing is typed yet. */
  hint?: () => string;
  enabled?: () => boolean;
  find: (query: string, editor: Editor, signal: AbortSignal) => Choice[] | Promise<Choice[]>;
}

/** Draws the list next to the text and handles its keys. The cursor never leaves the text. */
function listRenderer(
  menu: Menu,
  pluginKey: PluginKey,
  getError: () => string | null,
): SuggestionOptions<Choice, Choice>["render"] {
  return () => {
    const id = `${menu.name}-${crypto.randomUUID()}`;
    let renderer: ReactRenderer<unknown, ChoiceListProps> | null = null;
    let unmount: (() => void) | null = null;
    let stopEscape: (() => void) | null = null;
    let current: SuggestionProps<Choice, Choice> | null = null;
    let choices: Choice[] = [];
    let selected = 0;

    // After a space without a match, the person is writing a sentence and not a name.
    const hidden = () =>
      !current || (choices.length === 0 && !current.loading && current.query.includes(" "));

    const listProps = (): ChoiceListProps => ({
      id,
      title: menu.title(),
      choices,
      selected,
      loading: current?.loading ?? false,
      hint: current?.query ? null : (menu.hint?.() ?? null),
      error: getError(),
      onChoose: (choice) => current?.command(choice),
    });

    const show = () => {
      if (!renderer || !current) return;
      renderer.updateProps(listProps());
      renderer.element.hidden = hidden();
      const text = current.editor.view.dom;
      if (hidden() || choices.length === 0) text.removeAttribute("aria-activedescendant");
      else text.setAttribute("aria-activedescendant", choiceId(id, selected));
    };

    return {
      onStart: (props) => {
        current = props;
        choices = [];
        selected = 0;
        renderer = new ReactRenderer(ChoiceList, { editor: props.editor, props: listProps() });
        renderer.element.style.zIndex = "50";
        // Beside the text and not in the body, where an open dialog would block it.
        props.editor.view.dom.parentElement?.append(renderer.element);
        unmount = props.mount(renderer.element);
        props.editor.view.dom.setAttribute("aria-controls", id);
        stopEscape = onEscape(() => {
          if (hidden()) return false;
          exitSuggestion(props.editor.view, pluginKey);
          return true;
        });
        show();
      },
      onUpdate: (props) => {
        if (props.query !== current?.query) selected = 0;
        current = props;
        // The list stays while the next one loads, so it does not flicker.
        if (!props.loading) choices = props.items;
        selected = Math.min(selected, Math.max(0, choices.length - 1));
        show();
      },
      onKeyDown: ({ event }) => {
        if (hidden() || !current) return false;
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
          if (choices.length === 0) return false;
          const step = event.key === "ArrowDown" ? 1 : -1;
          selected = (selected + step + choices.length) % choices.length;
          show();
          return true;
        }
        if ((event.key !== "Enter" && event.key !== "Tab") || event.metaKey || event.ctrlKey) {
          return false;
        }
        if (current.loading) return true;
        const choice = choices[selected];
        if (!choice) return false;
        current.command(choice);
        return true;
      },
      onExit: (props) => {
        stopEscape?.();
        unmount?.();
        renderer?.destroy();
        renderer = null;
        current = null;
        const text = props.editor.isDestroyed ? null : props.editor.view.dom;
        text?.removeAttribute("aria-controls");
        text?.removeAttribute("aria-activedescendant");
      },
    };
  };
}

function suggestion(editor: Editor, menu: Menu) {
  let error: string | null = null;
  const pluginKey = new PluginKey(menu.name);
  return Suggestion<Choice, Choice>({
    editor,
    pluginKey,
    char: menu.char,
    allowSpaces: menu.spaces ?? false,
    allowedPrefixes: menu.after,
    debounce: menu.debounce ?? 0,
    floatingUi: { middleware: [shift({ padding: 8 })] },
    allow: ({ state }) => (menu.enabled?.() ?? true) && !isInCode(state),
    shouldShow: ({ query }) => !query.startsWith(" "),
    items: async ({ query, signal }) => {
      try {
        const found = await menu.find(query.trim(), editor, signal);
        error = null;
        return found;
      } catch (failure) {
        if (!signal.aborted) error = errorMessage(failure);
        return [];
      }
    },
    command: ({ range, props: choice }) => choice.run(editor, range),
    render: listRenderer(menu, pluginKey, () => error),
  });
}

/** Puts something in place of the typed text, followed by one space. */
function insert(editor: Editor, range: Range, content: object) {
  const next = editor.state.doc.textBetween(
    range.to,
    Math.min(range.to + 1, editor.state.doc.content.size),
  );
  const nodes = next === " " ? [content] : [content, { type: "text", text: " " }];
  editor.chain().focus().insertContentAt(range, nodes).run();
}

const most = 8;

/** The menus for people, pages and commands. */
export const Suggestions = Extension.create<{ getContext: GetContext | null }>({
  name: "suggestions",
  // Before the lists and code blocks, which use Enter and Tab as well.
  priority: 1100,
  addOptions: () => ({ getContext: null }),
  addProseMirrorPlugins() {
    const { editor } = this;
    const { getContext } = this.options;
    if (!getContext) return [];
    const workspaceId = () => getContext().props.workspaceId;

    const people: Menu = {
      name: "people",
      char: "@",
      title: () => t("editor.people"),
      spaces: true,
      after: [" ", "("],
      enabled: () => Boolean(workspaceId()),
      find: async (query) => {
        const queryClient = getContext().queryClient;
        const members = await queryClient.ensureQueryData(membersQuery(workspaceId() ?? ""));
        const ownId = queryClient.getQueryData<{ id: string }>(accountQuery.queryKey)?.id;
        const words = fold(query).split(/\s+/);
        const matching = members
          .map(({ user }) => user)
          .filter((user) => {
            const text = fold(`${user.name} ${user.owner_name ?? ""} ${user.email ?? ""}`);
            return !user.disabled_at && words.every((word) => text.includes(word));
          });
        const grouped = groupUsers(matching, ownId);
        const ordered = [
          ...grouped.people.map((user) => ({ user, group: t("common.group.people") })),
          ...grouped.agents.map((user) => ({ user, group: t("common.group.agents") })),
          ...grouped.programs.map((user) => ({ user, group: t("common.group.programs") })),
        ].slice(0, most);
        return ordered.map(({ user, group }) => ({
          id: user.id,
          label: personName(user),
          group,
          detail: isRunnerAgent(user)
            ? t("common.agent")
            : isProgramAgent(user)
              ? t("common.program")
              : (user.email ?? undefined),
          icon: <UserAvatar user={user} size="sm" decorative />,
          run: (editor, range) =>
            insert(editor, range, { type: "mention", attrs: { id: user.id, label: user.name } }),
        }));
      },
    };

    const pages: Menu = {
      name: "pages",
      char: "[[",
      title: () => t("editor.pages"),
      spaces: true,
      after: null,
      debounce: 150,
      hint: () => t("editor.pagesHint"),
      enabled: () => Boolean(workspaceId()),
      find: async (query, _editor, signal) => {
        const id = workspaceId() ?? "";
        const q = query.replace(/\]+$/, "");
        if (!q) return [];
        const { items: results } = await getContext().queryClient.fetchQuery({
          ...searchQuery(id, { q, kind: "page" }),
          retry: false,
        });
        // The person typed on, and this answer belongs to an older text.
        if (signal.aborted) return [];
        return results
          .filter(({ kind }) => kind === "page")
          .slice(0, most)
          .map((page) => {
            const title = page.title.trim() || t("editor.untitled");
            return {
              id: page.id,
              label: title,
              icon: <FileText aria-hidden="true" />,
              run: (editor, range) =>
                insert(editor, range, {
                  type: "text",
                  text: title,
                  marks: [{ type: "link", attrs: { href: `/p/${page.id}` } }],
                }),
            };
          });
      },
    };

    const commands: Menu = {
      name: "commands",
      char: "/",
      title: () => t("editor.commands"),
      after: [" "],
      find: (query, editor) => slashChoices(query, editor, getContext),
    };

    return [people, pages, commands].map((menu) => suggestion(editor, menu));
  },
});
