import { useQuery } from "@tanstack/react-query";
import { ImageIcon } from "lucide-react";
import {
  type CSSProperties,
  createContext,
  createElement,
  type MouseEvent,
  type ReactNode,
  use,
  useMemo,
} from "react";
import { peopleQuery } from "@/api/members";
import type { Person } from "@/api/types";
import { workspacesQuery } from "@/api/workspaces";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { personName } from "@/lib/person";
import { CodeBlock } from "./code-view";
import "./folds";
import { inOrder } from "./in-order";
import { chipAttributes, chipColor, type IssueRefs, useIssueRefs } from "./issue-refs";
import { parseMarkdown, unfolded } from "./markdown/blocks";
import { type Block, type Inline, type Item, outsideComments } from "./markdown/syntax";
import { plainText } from "./markdown/text";
import {
  findIssueKeys,
  isOwnPath,
  isSafeHref,
  isScreenPath,
  splitWidth,
  userLink,
} from "./references";
import { columnAttributes, watchTable } from "./table-box";
import { isIssueList, type LiveIssues, mostLiveIssues } from "./types";
import { isPlainClick, useFollow } from "./use-follow";
import "./content.css";

interface Surroundings {
  issues: IssueRefs;
  people: Map<string, Person>;
  /** The slug of the workspace, for the address of an issue. */
  slug: string | undefined;
  /** The headings that a link can lead to, in their order. */
  headings: Block[];
  onHeadingLink?: (index: number) => void;
  /** The blocks to draw as lists of issues, in their order. */
  issueLists: Block[];
  liveIssues?: LiveIssues;
  show?: Show;
}

/** For a screen that shows a text somewhere else than where it was written. */
export interface Show {
  /** Where a link or a picture leads on this screen. */
  address?: (href: string) => string;
  /** Other words for a link, or undefined to keep its own. */
  words?: (href: string, text: string) => string | undefined;
}

const SurroundingsContext = createContext<Surroundings>({
  issues: new Map(),
  people: new Map(),
  slug: undefined,
  headings: [],
  issueLists: [],
});

interface MarkdownProps {
  value: string;
  workspaceId?: string;
  /** Turns on a button beside each heading. It is told which one it is, counted from the top. */
  onHeadingLink?: (index: number) => void;
  /** Draws blocks with the language "issues" as lists. Without it they are code like any other. */
  liveIssues?: LiveIssues;
  show?: Show;
}

/** Rendered Markdown, without the editor. HTML in the text is shown as text. */
export function Markdown({ value, workspaceId, onHeadingLink, liveIssues, show }: MarkdownProps) {
  const { blocks, headings, issueLists } = useMemo(() => {
    const parsed = parseMarkdown(value);
    const inner = unfolded(parsed).map(({ block }) => block);
    const blocks = parsed.map(({ block }) => block);
    return {
      blocks,
      issueLists: issueListsIn(blocks),
      headings: inner.filter(({ type }) => type === "heading"),
    };
  }, [value]);
  const { found, hasMentions } = useMemo(
    () => ({ found: [...new Set(keysInBlocks(blocks))], hasMentions: blocksHaveMentions(blocks) }),
    [blocks],
  );
  const issues = useIssueRefs(workspaceId, found);
  const { data: peopleList } = useQuery({
    ...peopleQuery(workspaceId ?? ""),
    enabled: Boolean(workspaceId) && hasMentions,
  });
  const people = useMemo(
    () => new Map(peopleList?.map((person) => [person.id, person])),
    [peopleList],
  );
  const { data: workspaces } = useQuery({
    ...workspacesQuery,
    enabled: Boolean(workspaceId) && issues.size > 0,
  });
  const slug = workspaces?.find((workspace) => workspace.id === workspaceId)?.slug;
  const surroundings = useMemo(
    () => ({ issues, people, slug, headings, onHeadingLink, issueLists, liveIssues, show }),
    [issues, people, slug, headings, onHeadingLink, issueLists, liveIssues, show],
  );
  return (
    <SurroundingsContext value={surroundings}>
      <div className="rich-text">{renderBlocks(blocks)}</div>
    </SurroundingsContext>
  );
}

function blocksHaveMentions(blocks: Block[]): boolean {
  return blocks.some((block) => {
    switch (block.type) {
      case "paragraph":
      case "heading":
        return inlineHasMentions(block.children);
      case "quote":
      case "fold":
        return blocksHaveMentions(block.children);
      case "list":
        return block.items.some((item) => blocksHaveMentions(item.children));
      case "table":
        return block.rows.some((row) => row.some(inlineHasMentions));
      default:
        return false;
    }
  });
}

function inlineHasMentions(nodes: Inline[]): boolean {
  return nodes.some((node) => {
    if (node.type === "link") return userLink(node) !== null;
    return "children" in node && Array.isArray(node.children) && inlineHasMentions(node.children);
  });
}

function keysInBlocks(blocks: Block[]): string[] {
  return blocks.flatMap((block): string[] => {
    switch (block.type) {
      case "paragraph":
      case "heading":
        return keysInline(block.children);
      case "quote":
      case "fold":
        return keysInBlocks(block.children);
      case "list":
        return block.items.flatMap((item) => keysInBlocks(item.children));
      case "table":
        return block.rows.flat().flatMap(keysInline);
      default:
        return [];
    }
  });
}

function issueListsIn(blocks: Block[]): Block[] {
  return blocks.flatMap((block) => {
    if (block.type === "code") return isIssueList(block.language) ? [block] : [];
    if (block.type === "list") return block.items.flatMap((item) => issueListsIn(item.children));
    return block.type === "quote" || block.type === "fold" ? issueListsIn(block.children) : [];
  });
}

/** Keys in links and code are not turned into chips. */
function keysInline(nodes: Inline[]): string[] {
  return nodes.flatMap((node): string[] => {
    if (node.type === "text") return findIssueKeys(node.text).map(({ key }) => key);
    return "children" in node && node.type !== "link" ? keysInline(node.children) : [];
  });
}

function renderBlocks(blocks: Block[]): ReactNode {
  return inOrder(blocks.map(renderBlock));
}

function renderBlock(block: Block): ReactNode {
  switch (block.type) {
    case "paragraph":
      return <p>{renderInline(block.children)}</p>;
    case "heading":
      // The screen already has its h1.
      return createElement(
        `h${Math.min(block.level + 1, 6)}`,
        { "data-level": block.level },
        renderInline(block.children),
        block.children.length > 0 && <HeadingLink heading={block} />,
      );
    case "quote":
      return (
        <blockquote data-kind={block.kind ?? undefined}>
          {block.kind && <div className="callout-name">{t(`editor.callout.${block.kind}`)}</div>}
          {renderBlocks(block.children)}
        </blockquote>
      );
    case "fold":
      return (
        <details className="fold" open={block.open}>
          <summary>{block.label || t("editor.fold")}</summary>
          <div data-type="detailsContent">{renderBlocks(block.children)}</div>
        </details>
      );
    case "rule":
      return <hr />;
    case "code":
      return isIssueList(block.language) ? (
        <IssueList block={block} />
      ) : (
        <CodeBlock language={block.language} text={block.text} />
      );
    case "raw": {
      if (block.kind === "definition") return null;
      const pieces = outsideComments(block.text);
      const text = pieces
        .map((piece) => piece.replace(/<br\s*\/?>/gi, ""))
        .join("")
        .trim();
      return text ? <pre className="raw-html">{text}</pre> : null;
    }
    case "list": {
      const tasks = block.items.some((item) => item.checked !== null);
      const items = inOrder(block.items.map(tasks ? renderTask : renderItem));
      const type = tasks ? "taskList" : undefined;
      if (!block.ordered) return <ul data-type={type}>{items}</ul>;
      return (
        <ol data-type={type} start={block.start === 1 ? undefined : block.start}>
          {items}
        </ol>
      );
    }
    case "table": {
      const [header = [], ...rows] = block.rows;
      const heads = header.map((cell, i) => {
        const lines = block.rows.map((row) => longestLine(row[i] ?? []));
        const { chars, ...long } = columnAttributes(Math.max(...lines)) ?? {};
        const style = { textAlign: block.align[i] ?? undefined, "--chars": chars };
        return createElement("th", { ...long, style }, <p>{renderInline(cell)}</p>);
      });
      const cells = (row: Inline[][]) =>
        inOrder(
          row.map((cell, i) =>
            createElement(
              "td",
              { style: { textAlign: block.align[i] ?? undefined } },
              <p>{renderInline(cell)}</p>,
            ),
          ),
        );
      return (
        <div className="table-box" ref={(box) => (box ? watchTable(box) : undefined)}>
          <div className="tableWrapper">
            <table>
              <thead>
                <tr>{inOrder(heads)}</tr>
              </thead>
              <tbody>{inOrder(rows.map((row) => createElement("tr", null, cells(row))))}</tbody>
            </table>
          </div>
          <div className="table-bar" aria-hidden="true" tabIndex={-1}>
            <div />
          </div>
        </div>
      );
    }
  }
}

/** How many characters the longest line of a cell has. */
function longestLine(nodes: Inline[]): number {
  let longest = 0;
  let length = 0;
  const visit = (node: Inline) => {
    if (node.type === "break") length = 0;
    else if ("children" in node) node.children.forEach(visit);
    else length += "text" in node ? node.text.length : 1;
    longest = Math.max(longest, length);
  };
  nodes.forEach(visit);
  return longest;
}

function IssueList({ block }: { block: Block & { type: "code" } }) {
  const { issueLists, liveIssues } = use(SurroundingsContext);
  const { language, text } = block;
  if (!liveIssues) return <CodeBlock language={language} text={text} />;
  return <liveIssues.Block text={text} isLive={issueLists.indexOf(block) < mostLiveIssues} />;
}

function HeadingLink({ heading }: { heading: Block }) {
  const { headings, onHeadingLink } = use(SurroundingsContext);
  const index = headings.indexOf(heading);
  if (!onHeadingLink || index < 0) return null;
  return (
    <button
      type="button"
      className="heading-link"
      title={t("editor.headingLink")}
      aria-label={t("editor.headingLink")}
      onClick={() => onHeadingLink(index)}
    />
  );
}

function renderItem(item: Item): ReactNode {
  return <li>{renderBlocks(item.children)}</li>;
}

function renderTask({ checked, children }: Item): ReactNode {
  return (
    <li data-type="taskItem" data-checked={String(checked)}>
      <label>
        <input
          type="checkbox"
          checked={checked === true}
          disabled
          aria-label={t(checked ? "editor.taskDone" : "editor.taskOpen")}
        />
      </label>
      <div>{renderBlocks(children)}</div>
    </li>
  );
}

function renderInline(nodes: Inline[], inLink = false): ReactNode {
  return inOrder(nodes.map((node) => renderNode(node, inLink)));
}

function renderNode(node: Inline, inLink: boolean): ReactNode {
  switch (node.type) {
    case "text":
      return inLink ? node.text : <TextWithKeys text={node.text} />;
    case "code":
      return <code>{node.text}</code>;
    case "html":
      return node.text.startsWith("<!--") ? null : <span className="raw-html">{node.text}</span>;
    case "break":
      return <br />;
    case "strong":
      return <strong>{renderInline(node.children, inLink)}</strong>;
    case "em":
      return <em>{renderInline(node.children, inLink)}</em>;
    case "strike":
      return <s>{renderInline(node.children, inLink)}</s>;
    case "underline":
      return <u>{renderInline(node.children, inLink)}</u>;
    case "link": {
      const user = userLink(node);
      return (
        <SafeLink href={node.href} title={node.title} className={user ? "mention" : undefined}>
          {user ? <MentionText user={user} fallback={node.children} /> : <LinkText node={node} />}
        </SafeLink>
      );
    }
    case "image":
      return <Picture node={node} inLink={inLink} />;
  }
}

function LinkText({ node }: { node: Extract<Inline, { type: "link" }> }) {
  const { show } = use(SurroundingsContext);
  const words = show?.words?.(node.href, plainText(node.children));
  return words ?? renderInline(node.children, true);
}

function Picture({ node, inLink }: { node: Extract<Inline, { type: "image" }>; inLink: boolean }) {
  const { show } = use(SurroundingsContext);
  const { alt, title } = node;
  const { src: written, width } = splitWidth(node.src);
  const src = show?.address?.(written) ?? written;
  if (!isOwnPath(src)) {
    // Pictures from other sites are not loaded, so reading a text tells nobody about it.
    const text = (
      <span className="external-image">
        <ImageIcon aria-hidden="true" />
        {alt || src}
      </span>
    );
    if (inLink) return text;
    return (
      <SafeLink href={src} title={title}>
        {text}
      </SafeLink>
    );
  }
  const image = (
    <img src={src} alt={alt} title={title ?? undefined} width={width ?? undefined} loading="lazy" />
  );
  return inLink ? image : <SafeLink href={src}>{image}</SafeLink>;
}

function MentionText({
  user,
  fallback,
}: {
  user: { id: string; label: string };
  fallback: Inline[];
}) {
  const { people } = use(SurroundingsContext);
  const known = people.get(user.id);
  return known ? `@${personName(known)}` : renderInline(fallback, true);
}

interface SafeLinkProps {
  href: string;
  title?: string | null;
  className?: string;
  children: ReactNode;
}

function SafeLink({ href: written, title, className, children }: SafeLinkProps) {
  const follow = useFollow();
  const { show } = use(SurroundingsContext);
  const href = show?.address?.(written) ?? written;
  if (!isSafeHref(href)) return <span title={href}>{children}</span>;
  if (isScreenPath(href)) {
    const onClick = (event: MouseEvent) => {
      if (!isPlainClick(event)) return;
      event.preventDefault();
      follow(href);
    };
    return (
      <a href={href} title={title ?? undefined} className={className} onClick={onClick}>
        {children}
      </a>
    );
  }
  return (
    <a href={href} title={title ?? undefined} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

function TextWithKeys({ text }: { text: string }) {
  const { issues, slug } = use(SurroundingsContext);
  const parts: ReactNode[] = [];
  let end = 0;
  for (const { key, from, to } of issues.size > 0 ? findIssueKeys(text) : []) {
    const issue = issues.get(key);
    if (!issue) continue;
    parts.push(
      text.slice(end, from),
      <a
        {...chipAttributes(issue, text.slice(to))}
        className="issue-chip"
        style={{ "--status": chipColor(issue) } as CSSProperties}
        href={slug ? `/w/${slug}/issue/${key}` : undefined}
        onClick={(event) => {
          if (!isPlainClick(event)) return;
          event.preventDefault();
          openIssue(key);
        }}
      >
        {key}
      </a>,
    );
    end = to;
  }
  parts.push(text.slice(end));
  return inOrder(parts);
}
